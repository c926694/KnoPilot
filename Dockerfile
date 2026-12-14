FROM golang:1.26-alpine AS builder

WORKDIR /src
ARG GOPROXY=https://goproxy.cn,direct
ENV CGO_ENABLED=0 GOPROXY=${GOPROXY}

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
COPY testdata ./testdata

RUN go build -trimpath -ldflags="-s -w" -o /out/knopilot-server ./cmd/server && \
    go build -trimpath -ldflags="-s -w" -o /out/knopilot-worker ./cmd/worker

FROM alpine:3.23

WORKDIR /app
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /out/knopilot-server /usr/local/bin/knopilot-server
COPY --from=builder /out/knopilot-worker /usr/local/bin/knopilot-worker

RUN mkdir -p /app/.scratch/table-import

EXPOSE 28080
ENTRYPOINT ["/usr/local/bin/knopilot-server"]
