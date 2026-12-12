// Command seaf-fuse mounts a local Seafile installation read-only on Linux.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/haiwen/seafile-server/fileserver/internal/dbutil"
	"github.com/haiwen/seafile-server/fileserver/internal/seaffuse"
	"github.com/haiwen/seafile-server/fileserver/internal/seafserver"
	"github.com/hanwen/go-fuse/v2/fs"
	"gopkg.in/ini.v1"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "seaf-fuse:", err)
		os.Exit(1)
	}
}

func run() error {
	var conf, ccnet, data, logfile string
	var version, foreground bool
	var opts fs.Options
	opts.Name, opts.FsName = "seafile", "seaf-fuse"
	// A plain listing should not resolve every child against the live head.
	opts.DisableReadDirPlus = true
	for _, pair := range []struct {
		dst               *string
		short, long, help string
	}{
		{&conf, "F", "central-config-dir", "directory containing seafile.conf"},
		{&ccnet, "c", "config", "ccnet directory (default ~/.ccnet)"},
		{&data, "d", "seafdir", "data directory (default <ccnet>/seafile)"},
		{&logfile, "l", "logfile", "log path (default <data>/seaf-fuse.log, - for stderr)"},
	} {
		flag.StringVar(pair.dst, pair.short, "", pair.help)
		flag.StringVar(pair.dst, pair.long, "", pair.help)
	}
	flag.BoolVar(&version, "V", false, "show version")
	flag.BoolVar(&version, "version", false, "show version")
	flag.BoolVar(&foreground, "f", false, "stay in foreground")
	flag.Func("o", "ro,allow_other,default_permissions,noexec", func(value string) error {
		for _, opt := range strings.Split(value, ",") {
			switch opt {
			case "ro":
			case "allow_other":
				opts.AllowOther = true
			case "default_permissions", "noexec", "nosuid", "nodev":
				opts.Options = append(opts.Options, opt)
			default:
				return fmt.Errorf("unsupported mount option %q", opt)
			}
		}
		return nil
	})
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "Usage: seaf-fuse [options] MOUNTPOINT")
		flag.PrintDefaults()
	}
	flag.Parse()
	if version {
		fmt.Println("seaf-fuse (Go, Linux)")
		return nil
	}
	if flag.NArg() != 1 {
		return fmt.Errorf("expected one mount point, see --help")
	}
	if ccnet == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		ccnet = filepath.Join(home, ".ccnet")
	}
	if data == "" {
		data = filepath.Join(ccnet, "seafile")
	}
	if conf == "" {
		conf = data
	}
	if logfile == "" {
		logfile = filepath.Join(data, "seaf-fuse.log")
	}
	child := os.Getenv("_SEAF_FUSE_CHILD") == "1"
	if !child && logfile != "-" {
		out, err := os.OpenFile(logfile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer out.Close()
		log.SetOutput(out)
	}
	if !child && !foreground {
		return background(logfile)
	}
	ctx := context.Background()
	config, err := ini.Load(filepath.Join(conf, "seafile.conf"))
	if err != nil {
		return err
	}
	engine := config.Section("database").Key("type").String()
	stores, err := seafserver.OpenStores(ctx, engine, conf, data, ccnet)
	if err != nil {
		return err
	}
	defer stores.Close()
	if dbutil.MySQL(stores.Core) {
		lock, err := dbutil.LockDataDir(data, false)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	if os.Geteuid() == 0 {
		// mount(2) takes ro as a flag. fusermount takes it as a string.
		opts.DirectMountStrict = true
		opts.DirectMountFlags = syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV
	} else {
		opts.Options = append(opts.Options, "ro")
	}
	mount := flag.Arg(0)
	entries, err := os.ReadDir(mount)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("mount point %s is not empty", mount)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	root := seaffuse.NewRoot(stores, data, config.Section("fuse").Key("excluded_users").String())
	server, err := fs.Mount(mount, root, &opts)
	if err != nil {
		return err
	}
	if child {
		fmt.Println("ready")
		os.Stdout.Close()
	}
	done := make(chan struct{})
	go func() {
		server.Wait()
		close(done)
	}()
	for {
		select {
		case <-done:
			return nil
		case <-signals:
			if err := server.Unmount(); err != nil {
				log.Printf("unmount %s: %v", mount, err)
			}
		}
	}
}

// Re-exec before opening databases or mounting. Report success to the caller
// only after the child has completed the kernel handshake.
func background(logfile string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = append(os.Environ(), "_SEAF_FUSE_CHILD=1")
	cmd.Stderr = log.Writer()
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer pipe.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	var ready [6]byte
	if _, err := io.ReadFull(pipe, ready[:]); err != nil || string(ready[:]) != "ready\n" {
		cmd.Wait()
		return fmt.Errorf("mount failed, check log %s", logfile)
	}
	return cmd.Process.Release()
}
