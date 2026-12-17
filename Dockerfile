FROM docker.io/library/node:24-alpine AS frontend
WORKDIR /src
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
RUN npm install -g "$(node -p 'require("./package.json").packageManager')" && pnpm install --frozen-lockfile
COPY tsconfig.json ./
COPY frontend ./frontend
COPY web/templates ./web/templates
RUN pnpm build

FROM docker.io/library/golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
COPY --from=frontend /src/web/static/dist/ ./web/static/dist/
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /out/camp ./cmd/camp \
    && mkdir /out/data && chown 1000:1000 /out/data

FROM scratch
ENV TZ=Asia/Shanghai DATA_DIR=/data LISTEN_ADDR=:8000 GOMEMLIMIT=512MiB
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/camp /camp
COPY --from=build --chown=1000:1000 /out/data /data
USER 1000:1000
WORKDIR /data
EXPOSE 8000
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s CMD ["/camp", "healthcheck"]
ENTRYPOINT ["/camp"]
