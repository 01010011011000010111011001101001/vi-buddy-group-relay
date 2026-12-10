FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /out/relay .

FROM scratch
COPY --from=build /out/relay /relay
USER 65532:65532
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/relay"]
