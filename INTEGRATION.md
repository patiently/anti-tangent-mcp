# Integrating anti-tangent-mcp

`anti-tangent-mcp` is an advisory MCP server that helps prevent implementing-subagent drift
while working on **specced tasks, from an implementation plan or a spec**.

**Install and configure:** see [`README.md`](https://github.com/patiently/anti-tangent-mcp/blob/main/README.md).

| Part | Who reads it | Covers |
|---|---|---|
| [`core.md`](docs/protocol/core.md) | everyone | tool surface, scope and limits, §1 when the protocol applies, §6 FAQ and finding categories |
| [`authoring.md`](docs/protocol/authoring.md) | plan authors | §3 task-block format, normative test bodies, attestations, write-time comment guard, agent-network plans |
| [`implementer.md`](docs/protocol/implementer.md) | implementing subagents | §4 lifecycle, the paste-in dispatch clause, lightweight mode, CodeScene companion, §4.4 comment policy |
| [`controller.md`](docs/protocol/controller.md) | controllers | §5 plan-handoff gate, dispatch addendum, §5.3 DONE-gate, end-of-run reporting |
| [`outcome.md`](docs/protocol/outcome.md) | controllers, at the end of a run | §5.10 recording the independent review's outcome |
| [`cycle.md`](docs/protocol/cycle.md) | controllers | §7 the development cycle: stages, parallelism, roles, revisiting, investigating an error or missed bar |
| [`project-knowledge.md`](docs/protocol/project-knowledge.md) | controllers, only with a KB | prime/extract loop, note types, Basic Memory translation |

The seven parts live in `docs/protocol/`; the installer rewrites these paths to your local copy.

Section numbers are stable across the split: §1 and §6 are in `core.md`, §3 in `authoring.md`,
§4 in `implementer.md`, §5 in `controller.md` (§5.10 in `outcome.md`), §7 in `cycle.md`.

The authoritative design is
[`docs/superpowers/specs/2026-05-07-anti-tangent-mcp-design.md`](https://github.com/patiently/anti-tangent-mcp/blob/main/docs/superpowers/specs/2026-05-07-anti-tangent-mcp-design.md).
