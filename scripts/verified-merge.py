"""Reuse a complete PR run only for the exact tree tested against the old main."""

import json
import os
import re
import subprocess


def api(path):
    url = f"repos/{os.environ['GITHUB_REPOSITORY']}/{path}"
    return json.loads(subprocess.check_output(["gh", "api", url], timeout=15))


def verified_merge(sha, before):
    pulls = api(f"commits/{sha}/pulls")
    if len(pulls) != 1:
        return False
    pr = pulls[0]
    if (
        not pr["merged_at"]
        or pr["merge_commit_sha"] != sha
        or pr["base"]["ref"] != "main"
        or pr["head"]["repo"]["full_name"] != os.environ["GITHUB_REPOSITORY"]
    ):
        return False

    head = pr["head"]["sha"]
    runs = api(f"actions/workflows/ci.yml/runs?event=pull_request&head_sha={head}")
    run = max(runs["workflow_runs"], key=lambda r: r["run_number"], default=None)
    if not run or run["conclusion"] != "success":
        return False

    # A draft or partial result is insufficient. Expect 3 unit, 6 native, Docker and build.
    jobs = api(f"actions/runs/{run['id']}/jobs")
    if jobs["total_count"] != 11 or len(jobs["jobs"]) != 11:
        return False
    if any(job["conclusion"] != "success" for job in jobs["jobs"]):
        return False
    pattern = rf"Cross-build refs/pull/{pr['number']}/merge at ([0-9a-f]{{40}})"
    build = next((job for job in jobs["jobs"] if job["name"] == "build"), None)
    if not build:
        return False
    for step in build["steps"]:
        match = re.fullmatch(pattern, step["name"])
        if match and step["conclusion"] == "success":
            # Squash merges change commit IDs, but preserve the tested Git tree.
            merge = api(f"git/commits/{match[1]}")
            tree = subprocess.check_output(["git", "rev-parse", "HEAD^{tree}"], text=True).strip()
            return [p["sha"] for p in merge["parents"]] == [before, head] and merge["tree"]["sha"] == tree
    return False


if __name__ == "__main__":
    try:
        reuse = verified_merge(os.environ["GITHUB_SHA"], os.environ["BEFORE"])
    except (KeyError, TypeError, ValueError, OSError, subprocess.SubprocessError) as exc:
        print(f"Cannot verify PR checks ({exc}). Running the full suite.")
        reuse = False
    if reuse:
        print("The merged tree passed the full PR suite. Keeping Linux tests and cross-build.")
        with open(os.environ["GITHUB_OUTPUT"], "a") as output:
            print("reuse=true", file=output)
