#!/bin/sh
set -eu
exec xvfb-run -a -s "-screen 0 1365x900x24" /app/xfetch-social -config /app/config.yaml
