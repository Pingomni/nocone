# Written for release builds, but not yet built or run: this machine has no Docker.
FROM node:lts-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /nocone ./cmd/nocone

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /nocone /nocone
USER nonroot
EXPOSE 8443
ENTRYPOINT ["/nocone"]
CMD ["server"]
