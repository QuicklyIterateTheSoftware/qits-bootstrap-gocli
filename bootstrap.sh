#!/bin/sh
# The way in on a machine that has only Docker and git (qits-4814). It builds this CLI in a
# container, takes the program out of the build, and starts the launcher ON THE HOST, where it
# finds the paths, the user and the terminal it hands to the payload container. Run it from the
# directory that holds .env; every argument goes to the CLI:
#
#   git clone https://github.com/QuicklyIterateTheSoftware/qits-bootstrap-gocli.git
#   ./qits-bootstrap-gocli/bootstrap.sh bootstrap
set -eu
#
# QITS_ORG_URL, when set, is where the build clones qits-integrations-golib from instead of GitHub
# (port gap #27): the environment's value, or else a plain QITS_ORG_URL=<url> line of ./.env. The
# launcher reads .env in full when it builds the payload image; this script only needs that one
# line, and it never sources the file.
here=$(cd "$(dirname "$0")" && pwd)
launcher=$here/target/launcher
rm -rf "$launcher"
org=${QITS_ORG_URL:-}
if [ -z "$org" ] && [ -f .env ]; then
    org=$(sed -n 's/^[[:space:]]*QITS_ORG_URL[[:space:]]*[=:][[:space:]]*//p' .env | tail -n 1)
fi
# 2 is this CLI's own "it did not run"; docker's 1 would read as a deployment that never landed.
if [ -n "$org" ]; then
    docker build --target launcher --output "type=local,dest=$launcher" \
        --build-arg "QITS_ORG_URL=$org" \
        -f "$here/docker/Dockerfile.bootstrap" "$here" || exit 2
else
    docker build --target launcher --output "type=local,dest=$launcher" \
        -f "$here/docker/Dockerfile.bootstrap" "$here" || exit 2
fi
exec "$launcher/qits-bootstrap" "$@"
