# Upgrading

## From v0.2.0

Three changes since v0.2.0 can break a script:

- `mvdata instance get` and `mvdata instance delete` select the instance by `--name` alone. Passing `--vpc`, which v0.2.0 required, fails with `Error: unknown flag: --vpc`.
- `mvdata instance delete` prints `Instance "<name>" is being deleted`, because the instance stays listed until its machine has stopped. With `--wait` the command returns once the instance is gone and prints `Instance "<name>" deleted`, the message v0.2.0 printed at once.
- A failed command exits with the [status of the console's error code](secrets.md#exit-status), where v0.2.0 always exited with 1.
