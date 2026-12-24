#!/bin/sh
# Regenerates golden/plan-*.golden from the Java CLI (qits-bootstrap-cli c5916e09fdb1a13dc3a435e2c914b0b25b0e9bab).
set -e
P=/tmp/claude-1000/s/124156843802/scratchpad/javaplan
W=/workspace/agents/01a2a625-f4b3-7662-8c47-09cf47f266f7/qits-qits
J=$W/components/qits-bootstrap/qits-bootstrap-cli
SP=$P/src:$J/src/main/java:$J/src/test/java:$W/components/qits-bootstrap/qits-bootstrap-javalib/src/main/java:$W/components/qits-containers/qits-containers-javalib/src/main/java
cd $P && rm -rf out && mkdir out
javac -proc:none -nowarn -d out -cp "$(cat cp.txt)" -sourcepath "$SP" src/eu/wohlben/qits/cli/bootstrap/phases/PlanRun.java
# cwd = the Java repo, read only: EstateFixture reads src/test/resources/estate relative to it.
cd $J
for c in plan-full plan-skip-build plan-unwrap plan-unwrap-with-volumes plan-unwrap-with-data-volumes; do
  java -cp "$P/out:$(cat $P/cp.txt)" eu.wohlben.qits.cli.bootstrap.phases.PlanRun $c > $P/golden/$c.golden
done
