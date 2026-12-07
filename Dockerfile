# Static binary on an empty base: nothing to install, nothing to patch.
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /streamfault ./cmd/streamfault

FROM scratch
COPY --from=build /streamfault /streamfault
EXPOSE 9099
ENTRYPOINT ["/streamfault"]
CMD ["proxy", "--listen", ":9099", "--upstream", "http://llama:8080"]
