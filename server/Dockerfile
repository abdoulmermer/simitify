FROM golang:1.25-bookworm AS builder

WORKDIR /csh

COPY . .
RUN go mod download && go mod verify

ENV CGO_ENABLED=0

RUN go build -v -o ./cshapp .

FROM alpine AS runtime
WORKDIR /csh

COPY --from=builder /csh/cshapp /csh/cshapp
CMD ["/csh/cshapp"]