FROM python:3.12-slim AS build

WORKDIR /build
RUN pip install --no-cache-dir mkdocs==1.6.1 mkdocs-material==9.5.49

COPY deploy/docs/mkdocs.yml ./mkdocs.yml
COPY README.md ./docs/index.md
COPY docs/architecture.md ./docs/architecture.md

RUN mkdocs build --site-dir /out

FROM nginx:1.27-alpine

COPY --from=build /out /usr/share/nginx/html
EXPOSE 80
