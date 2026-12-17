FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY --from=kafka-consumer . /kafkaconsumer
RUN go mod edit -replace=idp-platform/kafkaconsumer=/kafkaconsumer && go mod download
COPY . .
RUN go mod edit -replace=idp-platform/kafkaconsumer=/kafkaconsumer && CGO_ENABLED=0 go build -o /server .
RUN apk add --no-cache font-dejavu
FROM scratch
COPY --from=build /usr/share/fonts/dejavu/DejaVuSans.ttf /fonts/DejaVuSans.ttf
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /server /server
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/server"]
