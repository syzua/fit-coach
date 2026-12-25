FROM golang:1.21-alpine AS build
WORKDIR /src
ENV GOPROXY=https://goproxy.cn,direct CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/fitcoach .

FROM alpine:3.19
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /out/fitcoach /app/fitcoach
ENV APP_ADDR=:8080
EXPOSE 8080
CMD ["/app/fitcoach"]
