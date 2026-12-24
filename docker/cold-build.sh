#!/bin/sh
# Builds this CLI from public addresses alone (qits-4814, the Go port's twin of the Java CLI's
# docker/cold-build.sh): GitHub, the public Go module proxy, and nothing of the platform. The
# program that brings the platform up cannot need the platform's registry to be built.
#
#   docker/cold-build.sh           the static binary the payload image runs, in target/qits-bootstrap
#
# docker/Dockerfile.bootstrap and the release gate (.config/qits/release-steps.yml, "build without
# the platform registry") both run this file, so the gate checks the build a bare machine does. It
# needs Go and git.
#
# WHY A COPY AND A REPLACE. go.mod requires qits.wohlben.eu/qits-integrations-golib, which only the
# platform's own Go registry serves. The build needs no other qits.wohlben.eu module: the golden
# masters are test-only (`go list -deps ./cmd/qits-bootstrap` names none of them). So the library is
# cloned from its repository at the release tag go.mod pins, and a temporary copy of this module
# replaces it with that clone. The checkout itself is never edited: go.mod and go.sum stay as
# committed, and a bump of go.mod is a bump here.
#
# The ten golden-masters requires of go.mod are never fetched, and GOPRIVATE below would send a
# fetch of one to qits.wohlben.eu, which does not answer: the build reads no go.mod of a module
# that provides none of its packages. Measured on 2026-12-24 with an empty module cache and a
# proxy that held no qits.wohlben.eu module at all: the build fetched seven third-party modules and
# no golden master. A golden master imported outside a _test.go file would break this build.
#
# Environment:
#   QITS_ORG_URL  where the repositories are cloned from; GitHub by default (also when empty). The
#                 release gate points it at the node's git mirror; inside docker/Dockerfile.bootstrap
#                 it is the build argument of that name, which bootstrap.sh and the launcher pass
#                 when the person set one.
#   GOPROXY       where the third-party modules come from; proxy.golang.org by default. Never set to
#                 an address of this script's own: the CI lease gives the platform's cache of it.
set -eu
cd "$(dirname "$0")/.."
here=$PWD
org=${QITS_ORG_URL:-https://github.com/QuicklyIterateTheSoftware}
golib=qits.wohlben.eu/qits-integrations-golib
out=$here/target/qits-bootstrap

# The version go.mod pins, in either spelling of a require: the block's line or a single one.
go_version=$(sed -n "s#^[[:space:]]*\(require[[:space:]]\{1,\}\)\{0,1\}$golib[[:space:]]\{1,\}\(v[^[:space:]]*\).*#\2#p" go.mod | head -n 1)
test -n "$go_version" || { echo "go.mod requires no $golib" >&2; exit 1; }

# Go's v0.YYYYMMDD.HMMSS is the release's calver tag YYYY.MDD.HMMSS (go-library's `publish
# modules` makes the one from the other): the month loses its leading zero, the day keeps two
# digits, the time is the same. v0.20261224.40016 is the tag 2026.1224.40016, v0.20260919.80759 is
# 2026.919.80759.
case "$go_version" in
    v0.[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9].[0-9]*) ;;
    *) echo "go.mod pins $golib at $go_version, which is no release version (v0.YYYYMMDD.HMMSS)" >&2
       exit 1 ;;
esac
date_part=${go_version#v0.}
time_part=${date_part#*.}
date_part=${date_part%%.*}
year=${date_part%????}
month_day=${date_part#????}
month_day=${month_day#0}
tag=$year.$month_day.$time_part

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

echo "building against qits-integrations-golib $tag ($go_version) from $org"
# Three attempts: one connection that breaks must not cost the whole build.
attempt=1
until git -c advice.detachedHead=false clone -q --depth 1 --branch "$tag" \
        "$org/qits-integrations-golib" "$work/qits-integrations-golib"; do
    rm -rf "$work/qits-integrations-golib"
    [ "$attempt" -lt 3 ] || { echo "cannot clone $tag of $org/qits-integrations-golib" >&2; exit 1; }
    attempt=$((attempt + 1))
    sleep 5
done

# The files the binary is built from, and nothing else: what the payload image copies.
mkdir "$work/src"
cp go.mod go.sum "$work/src/"
cp -R cmd internal "$work/src/"
cd "$work/src"
go mod edit -replace="$golib=$work/qits-integrations-golib"

# -mod=mod: the copy's go.sum lacks the clone's own hashes, and the go command may complete it.
# No checksum database knows a qits.wohlben.eu module, and no public proxy serves one.
export GOFLAGS=-mod=mod
export GOPRIVATE=qits.wohlben.eu
export GONOSUMDB=qits.wohlben.eu
export GONOSUMCHECK=qits.wohlben.eu
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
# Static, so the same file runs in the scratch launcher stage, on the host and in alpine.
export CGO_ENABLED=0
mkdir -p "$(dirname "$out")"
go build -trimpath -o "$out" ./cmd/qits-bootstrap
echo "built $out"
