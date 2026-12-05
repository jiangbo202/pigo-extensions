---
name: project-checks
description: Find the project's test commands, reproduce failures, and report the smallest useful next check.
---
Inspect the repository instructions, CI configuration and build manifests to identify the project's supported checks. Start with the smallest relevant test or build command and use the repository's normal toolchain.

For a failure, record the command, exit status, first relevant failure and source location. Distinguish compilation errors, test assertion failures and missing dependencies. Use the expected and observed values to identify where to investigate.

Fix code only when the user's request includes a fix. After a change, rerun the failing check and any directly affected tests. In the final summary, report what ran and its result. If a check could not run, give the reason and the corresponding command.
