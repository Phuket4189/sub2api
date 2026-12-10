# syntax=docker/dockerfile:1.7
FROM --platform=$BUILDPLATFORM node:24-alpine AS ui
WORKDIR /src/frontend
RUN corepack enable && corepack prepare pnpm@9.15.9 --activate
COPY frontend/package.json frontend/pnpm-lock.yaml ./
RUN --mount=type=cache,id=accountdesk-pnpm,target=/pnpm/store pnpm install --frozen-lockfile --store-dir=/pnpm/store
COPY frontend/ ./
COPY docs/legal/ /src/docs/legal/
ARG ACCOUNT_DESK_RELEASE
RUN test -n "$ACCOUNT_DESK_RELEASE" && node -e 'if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(process.env.ACCOUNT_DESK_RELEASE)) process.exit(1)' && ACCOUNT_DESK_RELEASE="$ACCOUNT_DESK_RELEASE" pnpm exec vite build --config vite.accountdesk.ts && test -s "dist-account-desk/$ACCOUNT_DESK_RELEASE/desk.html" && cp -R "dist-account-desk/$ACCOUNT_DESK_RELEASE" /bundle

FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine AS service
WORKDIR /src/backend
RUN apk add --no-cache git ca-certificates
COPY backend/go.mod backend/go.sum ./
COPY backend/ ./
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,id=accountdesk-go,target=/go/pkg/mod --mount=type=cache,id=accountdesk-objects,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOMAXPROCS=2 go build -p 2 -trimpath -ldflags='-s -w' -o /accountdesk ./cmd/accountdesk

FROM alpine:3.23
RUN apk add --no-cache ca-certificates curl
WORKDIR /app
COPY --from=service /accountdesk /usr/local/bin/accountdesk
COPY --from=ui /bundle/ /app/ui/
COPY deploy/accountdesk/desk-schema.sql /app/desk-schema.sql
ARG ACCOUNT_DESK_RELEASE
LABEL org.sub2api.accountdesk.release=$ACCOUNT_DESK_RELEASE
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/accountdesk"]
CMD ["serve"]
