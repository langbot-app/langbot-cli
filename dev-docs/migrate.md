`lbctl migrate --from SOURCE --to TARGET --dry-run --output json` checks the source and the installed native target. Use `--yes` instead of `--dry-run` to migrate. Each selector accepts an instance name or directory. Progress is printed to stderr independently of the JSON result.

The command stops the instances, moves the target's original data to `backups/pre-migrate-<timestamp>/data`, and copies the source's local stores and plugins. The source is preserved and stays stopped after success. An external relational database is **not** backed up: only identical Core versions may share it, so restarting the old Core after a failed migration does not require reversing a schema upgrade. Do not start both instances against it. Local SQLite sources may move to newer Core versions.

The native target retains its port. Local default webhook URLs follow the new port; public callback URLs are kept. Point any reverse proxy at the target before resuming traffic. Plugin `.venv` directories are not portable; the OSS runtime reconciles installed plugin requirements before launching workers. Dependency installation may need network access.

To return traffic to the old instance, stop the target before starting the source. To also recover the target's pre-migration contents, keep it stopped, move its current `data` directory aside, then move `backup_dir/data` back into place.
