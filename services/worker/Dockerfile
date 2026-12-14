# ffmpeg comes from Alpine's community build: it has libx264, libwebp and the
# tile/thumbnail filters the transcoder uses.
FROM --platform=linux/arm64 public.ecr.aws/docker/library/golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" \
    -o /out/worker ./services/worker/cmd/worker

FROM --platform=linux/arm64 public.ecr.aws/docker/library/alpine:3.21
RUN apk add --no-cache ca-certificates ffmpeg
COPY --from=build /out/worker /usr/local/bin/worker
USER 1000:1000
ENTRYPOINT ["/usr/local/bin/worker"]
