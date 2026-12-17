FROM node:22-slim AS build

WORKDIR /build
RUN npm init -y >/dev/null && npm install --no-audit --no-fund @scalar/api-reference@1.67.0

FROM nginx:1.27-alpine

COPY --from=build /build/node_modules/@scalar/api-reference/dist/browser /usr/share/nginx/html/scalar
COPY deploy/docs/index.html /usr/share/nginx/html/index.html
COPY docs/openapi.yaml /usr/share/nginx/html/openapi.yaml

EXPOSE 80
