# syntax=docker/dockerfile:1.7

# ---- Build stage ----
FROM golang:1.26 AS builder

ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src

# Cache the module layer. With no external dependencies this is a no-op,
# but the layering keeps the Dockerfile production-shaped.
COPY go.mod ./
RUN go mod download

COPY . .

# CGO disabled => fully static binary that runs on scratch and cross-builds
# cleanly for both amd64 and arm64. Empty TARGETARCH (plain `docker build`)
# falls back to the build host's architecture.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/patrol ./cmd/server

# ---- Runtime stage (scratch: only the binary remains) ----
FROM scratch

COPY --from=builder /out/patrol /patrol

# Asia/Shanghai is honoured via the embedded time/tzdata in the binary.
ENV TZ=Asia/Shanghai \
    PATROL_PORT=47409 \
    PATROL_DATA_PATH=/data/state.json

EXPOSE 47409

ENTRYPOINT ["/patrol"]
