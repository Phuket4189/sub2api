FROM mcr.microsoft.com/playwright/python:v1.58.0-noble@sha256:678457c4c323b981d8b4befc57b95366bb1bb6aa30057b1269f6b171e8d9975a
USER root
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 TMPDIR=/tmp
RUN python -m pip install --no-cache-dir playwright==1.58.0
WORKDIR /app
COPY worker.py relay.py /app/
USER pwuser
EXPOSE 8092
CMD ["python", "-I", "/app/worker.py"]
