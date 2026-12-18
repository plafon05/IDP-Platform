# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.24.13-alpine3.23@sha256:8bee1901f1e530bfb4a7850aa7a479d17ae3a18beb6e09064ed54cfd245b7191 AS build
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
WORKDIR /src

FROM build AS build-minio
ADD --checksum=sha256:be6d0bd3696c3a13a35f02d3a0280b64319c67918b4501c5c3d87f96d000085c https://codeload.github.com/minio/minio/tar.gz/refs/tags/RELEASE.2025-10-15T17-29-55Z /tmp/source.tar.gz
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,id=idp-storage-go-mod,target=/go/pkg/mod \
    --mount=type=cache,id=idp-storage-go-build,target=/root/.cache/go-build \
    tar -xzf /tmp/source.tar.gz --strip-components=1 && \
    GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -mod=readonly -trimpath -buildvcs=false -tags kqueue \
      -ldflags="-s -w -X github.com/minio/minio/cmd.Version=2025-10-15T17:29:55Z -X github.com/minio/minio/cmd.ReleaseTag=RELEASE.2025-10-15T17-29-55Z -X github.com/minio/minio/cmd.CommitID=9e49d5e7a648f00e26f2246f4dc28e6b07f8c84a -X github.com/minio/minio/cmd.ShortCommitID=9e49d5e7a648 -X github.com/minio/minio/cmd.CopyrightYear=2025" \
      -o /out/minio .

FROM build AS build-mc
ADD --checksum=sha256:29db22500374169a43951c7cef09daf19e7291ea5ba00ac10f321371b0a35b32 https://codeload.github.com/minio/mc/tar.gz/refs/tags/RELEASE.2025-08-13T08-35-41Z /tmp/source.tar.gz
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,id=idp-storage-go-mod,target=/go/pkg/mod \
    --mount=type=cache,id=idp-storage-go-build,target=/root/.cache/go-build \
    tar -xzf /tmp/source.tar.gz --strip-components=1 && \
    GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -mod=readonly -trimpath -buildvcs=false -tags kqueue \
      -ldflags="-s -w -X github.com/minio/mc/cmd.Version=2025-08-13T08:35:41Z -X github.com/minio/mc/cmd.ReleaseTag=RELEASE.2025-08-13T08-35-41Z -X github.com/minio/mc/cmd.CommitID=7394ce0dd2a80935aded936b09fa12cbb3cb8096 -X github.com/minio/mc/cmd.ShortCommitID=7394ce0dd2a8 -X github.com/minio/mc/cmd.CopyrightYear=2025" \
      -o /out/mc .

FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2 AS runtime
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

FROM runtime AS minio
COPY --from=build-minio /out/minio /usr/local/bin/minio
COPY --from=build-minio /src/LICENSE /src/NOTICE /licenses/minio/
EXPOSE 9000
ENTRYPOINT ["/usr/local/bin/minio"]

FROM runtime AS mc
COPY --from=build-mc /out/mc /usr/local/bin/mc
COPY --from=build-mc /src/LICENSE /src/NOTICE /licenses/mc/
ENTRYPOINT ["/usr/local/bin/mc"]
