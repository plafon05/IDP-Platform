FROM golang:1.24-alpine AS build
WORKDIR /src
COPY --from=kafka-consumer . /platform/kafkaconsumer
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /server .
FROM scratch
COPY --from=build /server /server
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/server"]
