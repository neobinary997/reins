"""Compare two offline Coding Agent checkouts with the same Go build cache."""

import argparse
import re
import statistics
import subprocess
import tempfile
import time
from pathlib import Path


def measure(directory, command):
    started = time.perf_counter()
    with subprocess.Popen(
        command, cwd=directory, stdout=subprocess.PIPE, stderr=subprocess.STDOUT
    ) as process:
        first = process.stdout.readline()
        visible = time.perf_counter()
        output = first + process.stdout.read()
        status = process.wait()
        finished = time.perf_counter()
    if status != 0 or not (b"preparing model request" in first or b"stop=completed" in first):
        raise RuntimeError(f"{directory} exited {status}, first line {first!r}\n{output!r}")
    runs = re.findall(rb"\bstop=completed steps=4 attempts=5 tools=4\b", output)
    verdicts = re.findall(rb"\bTestCompatibility=(pass|fail)\b", output)
    if len(runs) != 2 or verdicts != [b"pass", b"fail"] or output.count(b"TestCSV=pass") != 2:
        raise RuntimeError(f"unexpected acceptance results in {directory}\n{output!r}")
    return (visible - started) * 1000, (finished - started) * 1000


def compare(label, directories, commands, pairs):
    samples = {"old": [], "new": []}
    for pair in range(pairs + 1):
        order = ("old", "new") if pair % 2 == 0 else ("new", "old")
        for version in order:
            first, total = measure(directories[version], commands[version])
            run = f"pair={pair}" if pair else "warmup"
            print(
                f"{label} {run} {version} first_ms={first:.3f} total_ms={total:.3f}",
                flush=True,
            )
            if pair:
                samples[version].append((first, total))
    for index, metric in enumerate(("first", "total")):
        old, new = [
            statistics.median(row[index] for row in samples[version])
            for version in ("old", "new")
        ]
        print(
            f"{label} {metric} median_ms old={old:.3f} new={new:.3f} "
            f"speedup={old / new:.2f}x reduction={(1 - new / old) * 100:.2f}%",
            flush=True,
        )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("old", type=Path)
    parser.add_argument("new", type=Path)
    args = parser.parse_args()
    directories = {"old": args.old.resolve(), "new": args.new.resolve()}
    with tempfile.TemporaryDirectory(prefix="reins-cli-") as tmp:
        binaries = {}
        for version, directory in directories.items():
            binary = Path(tmp) / version
            subprocess.run(
                ["go", "build", "-o", binary, "./examples/coding"],
                cwd=directory,
                check=True,
            )
            binaries[version] = [binary]
        compare("binary", directories, binaries, 7)
        commands = {version: ["go", "run", "./examples/coding"] for version in directories}
        compare("go-run", directories, commands, 5)


if __name__ == "__main__":
    main()
