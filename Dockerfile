FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
RUN CGO_ENABLED=0 go build -o /arp-speaker .

FROM alpine
COPY --from=build /arp-speaker /arp-speaker
ENTRYPOINT ["/arp-speaker"]
