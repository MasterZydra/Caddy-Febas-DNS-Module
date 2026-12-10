FROM caddy:2.11.8-builder AS builder
WORKDIR /src
COPY . .
RUN xcaddy build v2.11.2 --with github.com/MasterZydra/Caddy-Febas-DNS-Module=.

FROM caddy:2.11.8
COPY --from=builder /src/caddy /usr/bin/caddy
