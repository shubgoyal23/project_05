# Build stage
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/country-search ./cmd/server

# Run stage: a static binary plus CA certificates for HTTPS to the upstream API.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/country-search /country-search
EXPOSE 8000
ENTRYPOINT ["/country-search"]
