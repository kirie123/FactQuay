FROM golang:1.25-bookworm AS build
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY *.go schema.sql review.html grants.sql ./
RUN CGO_ENABLED=0 go build -trimpath -o /factquay .

FROM debian:bookworm-slim
COPY --from=build /factquay /usr/local/bin/factquay
USER 65532:65532
ENTRYPOINT ["factquay"]
