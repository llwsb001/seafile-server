ARG C_IMAGE=seafile-mysql-compat:fa46d4c
FROM ghcr.io/astral-sh/uv:0.9.27@sha256:143b40f4ab56a780f43377604702107b5a35f83a4453daf1e4be691358718a6a AS uv
FROM ${C_IMAGE} AS runtime
ARG DEBIAN_FRONTEND=noninteractive
WORKDIR /opt/seafile-src
RUN ldd /opt/seafile/bin/seaf-server | grep libmysqlclient \
    && apt-get -o Acquire::Retries=3 update \
    && apt-get install -y --no-install-recommends \
      intltool libwebsockets-dev libldap2-dev libsasl2-dev libmemcached-dev \
      libcairo2 libxmlsec1-openssl redis-server tzdata xmlsec1 pkg-config \
      default-libmysqlclient-dev mysql-client

COPY --from=uv /uv /usr/local/bin/uv
COPY --from=compat /ci/checkout-pinned-source.sh /ci/sqlite-release-runtime.lock /opt/ci/
COPY runtime.lock /opt/ci/
RUN bash -euc 'source /opt/ci/sqlite-release-runtime.lock; \
    bash /opt/ci/checkout-pinned-source.sh https://github.com/haiwen/seafile.git "$SQLITE_RELEASE_CLIENT" seafile-client; \
    cd seafile-client; ./autogen.sh; ./configure --prefix=/opt/desktop --enable-ws --disable-static; make -j4; make install'
RUN bash -euc 'source /opt/ci/runtime.lock; source /opt/ci/sqlite-release-runtime.lock; \
    bash /opt/ci/checkout-pinned-source.sh https://github.com/llwsb001/seahub.git "$MYSQL_SEAHUB" seahub; \
    bash /opt/ci/checkout-pinned-source.sh https://github.com/haiwen/seafdav.git "$SQLITE_RELEASE_SEAFDAV" seafdav; \
    bash /opt/ci/checkout-pinned-source.sh https://github.com/haiwen/seafobj.git "$SQLITE_RELEASE_SEAFOBJ" seafobj'

COPY --from=compat /fixtures/v7/seahub-requirements.lock /ci/sqlite-release-dav-requirements.lock /opt/ci/
COPY install-python.sh /opt/ci/
# Avoid resolving the C checkout /opt/seafile-src/hiredis as a Python namespace package.
WORKDIR /opt/mysql-runtime
RUN bash /opt/ci/install-python.sh
COPY dav-mysql.lock /opt/ci/
RUN uv pip install --python /usr/bin/python3 --target /opt/mysql-runtime/davdeps \
        --no-deps -r /opt/ci/dav-mysql.lock
RUN PYTHONPATH=/opt/mysql-runtime/hubdeps:/opt/seafile-src/seafile-server/python:/opt/seafile-src/libsearpc \
        uv run --python /opt/mysql-runtime/seahub-python --no-project python -c 'import django, MySQLdb, redis, pysearpc, seafile' \
    && PYTHONPATH=/opt/mysql-runtime/davdeps:/opt/mysql-runtime/dav-hubdeps:/opt/seafile-src/seafile-server/python:/opt/seafile-src/libsearpc \
        /usr/bin/python3 -c 'import gunicorn, sqlalchemy, MySQLdb, redis, pysearpc, seafile, pymysql; from cryptography.hazmat.primitives.asymmetric import rsa; sqlalchemy.create_engine("mysql+pymysql://")'
