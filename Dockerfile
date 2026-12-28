FROM golang:1.24-alpine AS build
WORKDIR /src
COPY . ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /nexanode .
FROM eclipse-temurin:21-jre-alpine
RUN apk add --no-cache ca-certificates tar bash
COPY --from=build /nexanode /usr/local/bin/nexanode
ENV NEXANODE_DATA=/data
VOLUME /data
ENTRYPOINT ["nexanode"]
