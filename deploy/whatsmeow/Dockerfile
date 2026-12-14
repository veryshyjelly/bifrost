# Isolated diagnostic image; no production image or deployment changes.
FROM golang:1.27.4-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/bifrost ./cmd/bifrost
COPY cmd/native-store ./cmd/native-store
COPY internal ./internal
COPY migrations ./migrations
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /out/bifrost ./cmd/bifrost && \
    CGO_ENABLED=0 go build -mod=readonly -trimpath -o /out/native-store ./cmd/native-store
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/ /usr/local/bin/
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/native-store"]
CMD ["check"]
