#!/bin/sh
# The way in on a machine that has only Docker and git (qits-4814). It builds this CLI in a
# container, takes the program out of the build, and starts the launcher ON THE HOST, where it
# finds the paths, the user and the terminal it hands to the payload container. Run it from the
# directory that holds .env; every argument goes to the CLI:
#
#   git clone https://github.com/QuicklyIterateTheSoftware/qits-bootstrap-gocli.git
#   ./qits-bootstrap-gocli/bootstrap.sh bootstrap
set -eu
here=$(cd "$(dirname "$0")" && pwd)
launcher=$here/target/launcher
rm -rf "$launcher"
# 2 is this CLI's own "it did not run"; docker's 1 would read as a deployment that never landed.
docker build --target launcher --output "type=local,dest=$launcher" \
    -f "$here/docker/Dockerfile.bootstrap" "$here" || exit 2
exec "$launcher/qits-bootstrap" "$@"
