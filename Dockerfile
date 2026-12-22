# The observatory as a container, for the observatory service in
# compose.yml. The build copies .git so Go embeds the version and commit
# that observatory --version and observatory_build_info report.
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /observatory ./cmd/observatory

# The binary is static and trusts only the lnd certificate it is given, so
# the image needs nothing else.
FROM scratch
COPY --from=build /observatory /observatory
ENTRYPOINT ["/observatory"]
