FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /genduty ./cmd/genduty

FROM gcr.io/distroless/static:nonroot
COPY --from=build /genduty /genduty
WORKDIR /data
ENTRYPOINT ["/genduty", "-config", "/data/config.yml"]
