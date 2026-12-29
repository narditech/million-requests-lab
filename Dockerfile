FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags=-s -o /out/ ./cmd/...

# What infra/aws/lab.sh uploads: arm64 for Lambda, amd64 for the load generator.
FROM build AS build-aws
ARG LAMBDA_ARCH=arm64
ENV CGO_ENABLED=0
RUN GOARCH=$LAMBDA_ARCH go build -trimpath -tags lambda.norpc -ldflags=-s -o /aws/api/bootstrap ./cmd/aws-api \
 && GOARCH=$LAMBDA_ARCH go build -trimpath -tags lambda.norpc -ldflags=-s -o /aws/worker/bootstrap ./cmd/aws-worker \
 && GOARCH=amd64 go build -trimpath -ldflags=-s -o /aws/ ./cmd/loadgen ./cmd/verify

FROM scratch AS aws
COPY --from=build-aws /aws/ /

FROM scratch
COPY --from=build /out/ /
USER 65532:65532
