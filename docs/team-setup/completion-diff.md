# Writing the completion diff

Why the diff recipe in step 3 of the implementer clause (§4.2 of
[`implementer.md`](../protocol/implementer.md)) is written the way it is. The clause
carries every instruction; this page carries the reasons.

```bash
f=$(mktemp "$(git rev-parse --absolute-git-dir)/anti-tangent-change-XXXXXX") &&
  git add -- <task paths> && git diff HEAD -- <task paths> > "$f"
```

- **The git directory** is inside the repository, writable, and never tracked by git.
- **`--absolute-git-dir`, not `--git-dir`.** The latter prints a relative `.git` in a normal
  checkout, which fails the server's absolute-path check. The absolute form also resolves in
  a worktree, where `.git` is a file and `"$PWD/.git/..."` dies with `Not a directory`.
- **`mktemp`** keeps the name unique to your task. A fixed name in a git directory another
  agent also writes to (parallel tasks, a shared worktree) is clobbered by whoever writes
  last, and `validate_completion` then reviews, and discloses, the other task's evidence.
- **The run of `X`s ends the template.** BSD and macOS `mktemp` reject a suffix after it, and
  the server reads the file by path, not by extension.
- **Both the `git add` and the `git diff` carry the pathspec.** The whole diff goes to a
  third-party reviewer LLM, so an unscoped stage-and-diff discloses every change in the
  worktree that git does not ignore: unrelated tracked edits, scratch files, another task's
  half-finished work.
- **Committed work** is diffed from the commit the task started at, because `git diff HEAD`
  is then empty. An empty diff file is rejected with a structured error, not a silent pass.
- **New files on an `agent_code` task** go in the diff, not in `final_files`: only the lines a diff
  adds are checked for matching on free-form text, so a file sent only as `final_files` is not.
- **Truncation checks** apply to the content the server read, so a file holding `// snip` or a
  bare `...` line is rejected exactly as inline evidence would be.
- **`ANTI_TANGENT_PLAN_ROOTS`.** A bare `/tmp` path does not satisfy a roots list scoped to
  your project directories. Neither does the answer a worktree gives,
  `<main-checkout>/.git/worktrees/<name>`, when the list covers only the worktree directory.
  Use a file inside a listed root then, and delete it afterwards.

The same recipe makes the `diff_path` of a `check_progress` call.
