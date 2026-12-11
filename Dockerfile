FROM golang:1.25-alpine AS build
WORKDIR /src
ADD sixm-hosted-source.tar.gz /src/
RUN go mod download
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /out/relay ./cmd/sixm-hosted-relay

FROM scratch
COPY --from=build /out/relay /relay
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
USER 65532:65532
ENV PORT=8080 SIXM_PROFILE_CAR_OWNERSHIP=1
EXPOSE 8080
ENTRYPOINT ["/relay"]
