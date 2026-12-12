#!/bin/bash
set -eu
cd "$(dirname "$0")"
exec go run ./fnpack
