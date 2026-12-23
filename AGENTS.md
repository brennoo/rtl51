# Agent Guidelines for `rtl51`

## DW8051 & RTL837x Hardware Reference

Before changing DW8051 CPU, timer, interrupt, serial (UART), or memory/SFR-bus behavior in `pkg/mcs51`, `pkg/soc`, `pkg/machine`, `pkg/fabric/rtl837x`, or `pkg/fabric/rtl8367`, consult [`docs/reference/README.md`](docs/reference/README.md):

1. Check [`docs/reference/rtl837x-core-configuration.md`](docs/reference/rtl837x-core-configuration.md) first to verify whether a DW8051 synthesis option or custom SFR exists on the RTL837x target.
2. Treat the Synopsys *DW8051 MacroCell Solution Databook* (v3.2a) notes in `docs/reference/` as the behavioral specification for implemented core features; do not substitute generic 12-clock 8051 timing assumptions.
3. When changing emulated hardware behavior, update the corresponding note in `docs/reference/` and add or update regression tests (`go test -race -short ./...`).
4. Mark unverified hardware details explicitly as uncertain rather than guessing, and back target-specific **Confirmed** claims with concrete firmware or code evidence (e.g., `image@offset: bytes`, noting code offsets are `file_offset - 2` for `00 40` full flash dumps and `file_offset - 0x14` for `12 34 56 78` update images).

## Code Hygiene & Change Discipline

Keep the codebase minimal and avoid accidental complexity:

1. **Reuse and consolidate:** Search before writing; extend existing implementations rather than adding parallel ones, and remove superseded code, wrappers, or parity tests in the same commit.
2. **Avoid speculative surface area:** Do not add abstractions, hooks, fallback paths, or exported symbols without a demonstrated need; justify any new package, interface, or dependency.
3. **Document workarounds:** Explain the concrete hardware or firmware reason behind every workaround.
4. **Shrink diffs:** Review every change for opportunities to delete code rather than add it.
