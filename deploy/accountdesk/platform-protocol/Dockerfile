# Protocol-only Platform worker. No browser, no X server, no Playwright.
FROM python:3.12-slim

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    HOME=/tmp/deskproto-home \
    PROTOCOL_VENDOR=/opt/desk-protocol/protocol/vendor \
    PROTOCOL_LISTEN_PORT=8092

# Node runs the official Sentinel SDK inside a VM; the protocol client shells out to it.
RUN apt-get update \
 && apt-get install -y --no-install-recommends nodejs \
 && rm -rf /var/lib/apt/lists/* \
 && node --version

RUN pip install --no-cache-dir curl_cffi==0.13.0

WORKDIR /opt/desk-protocol
COPY vendor/ /opt/desk-protocol/protocol/vendor/
COPY worker.py /opt/desk-protocol/worker.py

RUN useradd --uid 65532 --no-create-home --shell /usr/sbin/nologin deskproto \
 && chown -R 65532:65532 /opt/desk-protocol
USER 65532:65532

EXPOSE 8092
CMD ["python", "-B", "/opt/desk-protocol/worker.py"]
