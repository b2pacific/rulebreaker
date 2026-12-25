FROM node:26-alpine AS ui
WORKDIR /src/ui
COPY ui/package.json ui/package-lock.json ./
RUN npm ci
COPY ui/ ./
RUN npm run build

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/ui/dist ./ui/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /rulebreaker ./cmd/rulebreaker

FROM debian:stable-slim
RUN apt-get update && apt-get install -y --no-install-recommends z3 ca-certificates && rm -rf /var/lib/apt/lists/*
COPY --from=build /rulebreaker /usr/local/bin/rulebreaker
USER 65532:65532
EXPOSE 8088
ENTRYPOINT ["rulebreaker"]
CMD ["serve", "-listen", "0.0.0.0:8088"]
