FROM golang:1.26.0 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /RTSPtoWeb .

FROM gcr.io/distroless/static-debian12
WORKDIR /app
COPY --from=build /RTSPtoWeb /app/RTSPtoWeb
COPY --from=build /src/web /app/web
COPY config.json /app/config.json
EXPOSE 8083
ENTRYPOINT ["/app/RTSPtoWeb"]
CMD ["-config", "/app/config.json"]
