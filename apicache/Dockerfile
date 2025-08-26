FROM --platform=$BUILDPLATFORM golang AS builder
ARG TARGETOS
ARG TARGETARCH
WORKDIR /usr/src/
COPY . .
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} CGO_ENABLED=0 /usr/local/go/bin/go build -o /usr/local/bin/apicache ./...

FROM scratch
COPY --from=builder /usr/local/bin/apicache /usr/local/bin/apicache
COPY ./db/ /var/lib/apicache/
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/apicache"]
