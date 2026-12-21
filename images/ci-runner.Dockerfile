# Internal Jobs CI protocol image. Build only; no publication/dispatch matrix.
# Repository commands run inside Firecracker after the guest marker/proof checks.
FROM --platform=$BUILDPLATFORM public.ecr.aws/docker/library/golang:1.26.12@sha256:32e4116251cf38ec753a68834050bf4c973d3fd6678ffc02a0d932d1bcd4b0f3 AS build
ARG TARGETARCH=amd64
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -buildvcs=false -ldflags='-s -w' -o /out/gregale-ci-runner ./cmd/ci-runner

FROM public.ecr.aws/docker/library/debian:12-slim@sha256:89752e4ca018819124905ecbc6990f385c0e2aab3b7cf7ccb104d7ad3fc5ab5b
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/gregale-ci-runner /usr/local/bin/gregale-ci-runner
WORKDIR /workspace
ENTRYPOINT ["/usr/local/bin/gregale-ci-runner", "v1"]
