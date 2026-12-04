FROM golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS build
WORKDIR /src
ARG VERSION=dev
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/folio ./cmd/folio && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/folio /folio
COPY --from=build --chown=65532:65532 /out/data /data
ENV FOLIO_DATA_DIR=/data FOLIO_PRIVATE_ADDR=:8080

USER 65532:65532
VOLUME /data
EXPOSE 8080 8081
ENTRYPOINT ["/folio"]
