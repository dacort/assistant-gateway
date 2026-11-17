FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/assistant-gateway .

# Root user on purpose: Fly volumes mount root-owned at /data.
FROM gcr.io/distroless/static-debian12
COPY --from=build /out/assistant-gateway /assistant-gateway
COPY policy.yaml /etc/assistant-gateway/policy.yaml
ENV DATA_DIR=/data POLICY_PATH=/etc/assistant-gateway/policy.yaml LISTEN_ADDR=:8080
EXPOSE 8080
ENTRYPOINT ["/assistant-gateway"]
