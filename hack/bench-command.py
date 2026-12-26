"""Measure user-visible command latency after the isolated Kind suite."""

import os
import subprocess
import tempfile
import time
import uuid


def measure():
    name = "command-" + uuid.uuid4().hex[:10]
    runner = "example.com/rc-runner:" + os.environ["E2E_IMAGE_TAG"]
    cli = ["bin/rcctl", "-n", "rc-bench"]
    command = [*cli, "exec", "--no-env-passthrough", name, "--", "true"]

    def run(*args):
        subprocess.run(args, check=True, stdout=subprocess.DEVNULL, timeout=180)

    def wait(predicate):
        run("kubectl", "-n", "rc-bench", "wait", "workspace/" + name,
            "--timeout=150s", "--for=" + predicate)

    print("## Time to successful rcctl exec (ms)\n")
    print("| transition | ready | first command from start | hot 1 | hot 2 | hot 3 |")
    print("|---|---|---|---|---|---|")
    for action in ("create", "wake", "wake"):
        started = time.monotonic()
        if action == "create":
            run(*cli, "workspace", "create", name, "--image", runner,
                "--storage-class", "csi-hostpath-sc", "--size", "1Gi", "--wait")
        else:
            run(*cli, "workspace", "start", name)
            wait("condition=Ready")
        ready = time.monotonic() - started
        run(*command)
        samples = [ready, time.monotonic() - started]
        for _ in range(3):
            started = time.monotonic()
            run(*command)
            samples.append(time.monotonic() - started)
        print("|", action, "|", " | ".join(f"{s * 1000:.1f}" for s in samples), "|", flush=True)
        run(*cli, "workspace", "stop", name)
        wait('jsonpath={.status.conditions[?(@.type=="Ready")].reason}=Suspended')
    run("kubectl", "-n", "rc-bench", "delete", "workspace", name, "--timeout=150s")


if __name__ == "__main__":
    # Use only the disposable cluster created for the lifecycle suite.
    cluster = os.environ.get("BENCH_KIND_CLUSTER", "rc-bench-kind")
    with tempfile.NamedTemporaryFile() as config:
        subprocess.run(["kind", "get", "kubeconfig", "--name", cluster],
                       stdout=config, check=True)
        os.environ["KUBECONFIG"] = config.name
        measure()
