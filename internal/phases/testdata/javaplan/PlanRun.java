package eu.wohlben.qits.cli.bootstrap.phases;
import eu.wohlben.qits.cli.bootstrap.config.TestConfig;
import eu.wohlben.qits.cli.bootstrap.engine.Phase;
import eu.wohlben.qits.cli.bootstrap.engine.PhaseContext;
import eu.wohlben.qits.cli.bootstrap.platform.EstateFixture;
import eu.wohlben.qits.cli.bootstrap.proc.RunLog;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.*;

public class PlanRun {
  public static void main(String[] a) throws Exception {
    String which = a[0];
    Map<String, String> env = new HashMap<>(Map.of("QITS_DOMAIN", "qits-dev.eu", "QITS_PUBLIC_IP", "203.0.113.7"));
    if (which.equals("plan-skip-build")) env.put("QITS_SKIP_BUILD", "1");
    Path tmp = Files.createTempDirectory("javaplan");
    Boot boot = new Boot(TestConfig.from(env), new RunLog(tmp.resolve("run.log")));
    boot.deriveEstateFrom(EstateFixture.checkouts());
    List<Phase> phases;
    switch (which) {
      case "plan-unwrap" -> phases = new UnwrapPhases(boot, false, false, false).build();
      case "plan-unwrap-with-volumes" -> phases = new UnwrapPhases(boot, true, false, false).build();
      case "plan-unwrap-with-data-volumes" -> phases = new UnwrapPhases(boot, false, true, false).build();
      default -> {
        List<Phase> expanded = new ArrayList<>(BootstrapPlan.build(boot));
        int at = -1;
        for (int i = 0; i < expanded.size(); i++) if (expanded.get(i).id().equals("plan-train")) at = i;
        List<Phase> train = new ArrayList<>();
        PhaseContext ctx = new PhaseContext() {
          @Override public void log(String line) { }
          @Override public void status(String status) { }
          @Override public void note(String note) { }
          @Override public void warn(String message) { }
          @Override public void then(List<Phase> followUps) { train.addAll(followUps); }
        };
        expanded.get(at).action().run(ctx);
        expanded.addAll(at + 1, train);
        phases = expanded;
      }
    }
    StringBuilder out = new StringBuilder();
    for (Phase p : phases) out.append(p.id()).append('\n');
    System.out.print(out);
  }
}
