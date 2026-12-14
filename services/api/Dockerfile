# The ECS task is ARM64/Graviton. Hardcoding the platform means a plain
# `docker build` produces the same image as CI's buildx build.
FROM --platform=linux/arm64 public.ecr.aws/docker/library/golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" \
    -o /out/api ./services/api/cmd/server

FROM --platform=linux/arm64 public.ecr.aws/docker/library/alpine:3.21
RUN apk add --no-cache ca-certificates
COPY --from=build /out/api /usr/local/bin/api
USER 1000:1000
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/api"]
