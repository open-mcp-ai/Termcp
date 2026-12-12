# Release preparation

This is the whole procedure. If you are an agent asked to "cut a release",
follow it literally — every step here is enforced by something in the repo, and
the enforcement is listed so you can tell a real failure from a stale doc.

## Branches

- **`dev` is the development line, and the release is cut on it.** One line,
  rebased, no merge commits: work lands with `git rebase` onto `dev`, never with
  a merge that drags the other branch's history in. `make prepare-release` runs
  **on `dev`**, so the release commit is part of the line that produced it.
- **`main` only follows `dev`.** It moves to `dev`'s tip when a release is cut
  and is never developed on. It carries no commit `dev` does not have.
- **`main` must be an ancestor of `dev`, always.** That is the invariant the
  whole procedure exists to keep, and every other rule here is a consequence of
  it. `main`'s tip is what the last release shipped; a `dev` that contains it
  can be released by moving `main` forward, and nothing has to be merged.

**Why the invariant, and what breaks without it.** The procedure used to run
`prepare-release` on a `release/vX.Y.Z` branch, merge that branch into `main`,
and then bring "the same commit" back to `dev` by rebase or cherry-pick. A
cherry-pick is not the same commit: it has a new hash, so from that moment
`main`'s tip is not an ancestor of `dev` and the two lines are parallel. The
next release then has to be a three-way merge of two lines that both contain
the same work under different hashes — which is why v0.2.10 opened with a
`CHANGELOG.md` conflict whose resolution was "keep ours", and why every cycle
would have produced another one. Measured before the repair: all 21 of `main`'s
commits had patch-equivalent twins on `dev` (`git cherry dev origin/main` was
21 × `-`, no `+`), and `git merge-base --is-ancestor origin/main dev` was
false.

**If the invariant is broken, restore it in one move:**

```
git rebase origin/main dev   # replays only dev's own commits; a
                            # patch-equivalent twin is skipped
```

The tree does not change (check it: `git diff dev@{1} dev` is empty), so this
is a history repair and not a code change. It rewrites `dev`'s hashes, which is
why `dev` is the branch that gets rebased and `main` is the branch that does
not: `main`'s history is what the release tags point into.

`TestUnreleasedDoesNotRepeatAPublishedEntry` is the mechanical half of this: it
fails when a published entry is still sitting under `## Unreleased`, which is
what a release commit that never reached `dev` leaves behind. It has been red
twice (v0.2.7, v0.2.8-rc.3).

## Ordinary development

User-facing changes accumulate under `## Unreleased` in `CHANGELOG.md`, and the
Unreleased section must be written **before** the release is cut — `make
prepare-release` only moves those notes into a dated section, it never writes
them.

**What goes in: the change since the last release.** `git log vX.Y.Z..HEAD`
(plus `git diff --stat` for scope) is the input. That is the standard for both
whether a change is listed and how it is described: if a reader of the previous
release would not notice the difference, it does not belong here. Dependency
bumps, refactors with no visible effect, test-only changes and CI tweaks are
noise at this granularity.

**How detailed: one short paragraph per entry, two or three sentences.** Enough
for someone to know what changed and whether it affects them, not a design
note. This file is read by users scanning a release; the reasoning belongs in
the commit message and the code comment, which is where the next person will
look when they touch that code. If a note has grown past a paragraph, the
detail is in the wrong place.

Aim for a handful of entries per release, grouped under the existing headings
(`### 新增` / `### 改进` / `### 修复`). The long entries already in this file's
history are the previous style; do not add to them.

**Compressing a big cycle.** Some releases carry too many changes to shrink to
a paragraph each — a feature built over several commits, plus the fixes to
the fixes. Write those entries from the **difference between the two releases**,
not from the commit list: collapse the back-and-forth and describe the end
state. Work that was introduced and corrected inside the same cycle is not two
entries — a reader coming from the previous release never saw the broken
intermediate, so `v0.2.7 -> v0.2.8` is the only comparison that exists. A
subsystem rebuilt three times gets one entry saying what it does now, not three
saying what happened. The same rule removes a commit's worth of noise when the
end state is unchanged (a refactor with no visible effect, work reverted before
release).

`server.json` keeps naming the latest **final** release while development
continues.

## Cutting a release

**On `dev`, not on a branch cut from it.** The release commit has to end up on the
development line anyway (see Branches), and making it there is what keeps `main`
an ancestor of `dev` instead of a parallel line.

1. `make prepare-release RELEASE_VERSION=vX.Y.Z` **on `dev`** — moves the current
   Unreleased notes into a dated `## vX.Y.Z — YYYY-MM-DD` section and updates the
   version and OCI identifier in `server.json`.
2. Review and edit the notes. They are the release's permanent record — check
   them against `git log <last release>..HEAD`: every user-visible change
   present, nothing that only matters to a developer.
3. `make check-release RELEASE_VERSION=vX.Y.Z`, then
   `python3 -m unittest discover -s scripts -p '*_test.py'`.
4. Push `dev` and let the `Test` workflow run on it. In GitHub branch protection,
   require `test (ubuntu-latest)`, `test (macos-latest)` and
   `test (windows-latest)` on both `main` and `dev`. A workflow that merely runs
   does not prevent merging. A rehearsal tag is the other option and needs no
   branch to move (see below).
5. Tag that same commit `vX.Y.Z`, then move `main` to it:

   ```
   git push origin vX.Y.Z
   git push --force-with-lease origin <tagged-commit>:main
   ```

   `main` moves by fast-forward in the ordinary case — `dev` contains it — so the
   `--force-with-lease` is there to make a broken invariant fail instead of
   silently discarding commits. If it does reject, `main` holds something `dev`
   does not: repair that first (Branches, above), do not force over it.

Committing and pushing still require the human approval described in `AGENTS.md`.

`main` is a pointer to what was shipped, not a second line of development: it
carries no commit `dev` does not have, and no PR is merged into it. The release
PR that used to exist between the two branches was a second place for this
procedure to live, and the place where the branches came apart.

Both tag-triggered workflows check the committed files against the tag before
building or publishing. They never rewrite `server.json` in the runner — that
used to hide stale metadata in the repository.

### Rehearsing the build before the version exists

A version tag can only be pushed once, and it must point at the commit you mean to ship,
so the three-OS run is worth having BEFORE it exists. Push a rehearsal tag instead:

```
git tag test-v0.2.10-rc.2 <commit> && git push origin test-v0.2.10-rc.2
```

`test-*` is the one tag prefix `Test` listens for and the two publish workflows ignore —
they match `v*` only — so this runs the same three legs on the same commit and creates no
release, no registry entry and no dated changelog section. Delete it afterwards

```
git push origin :refs/tags/test-v0.2.10-rc.2 && git tag -d test-v0.2.10-rc.2
```

A tag that is not `v*` is not a version, and nothing in this repo reads it as one.

## Pre-releases (`-rc.N`)

A tag with an `-rc.N` suffix is an **internal test build**: binaries and a
container image for people who know what they are testing. It is never
published to the MCP Registry and never moves `:latest`.

**Run the interface alignment pass first** (`docs/agents/interface-alignment.md`): a
reader with nothing but the termcp tools reproduces what the release can do, and its
coverage table plus every contradiction it quoted go into the rc's notes. An rc is the
first build people and agents actually use, so an interface claim that is wrong here
becomes a habit in the final release.

An rc is cut on `dev` like any other release, so it is the changelog heading and the tag
that name the build — the branch is the same one everything else lands on.

```
make prepare-release RELEASE_VERSION=v0.2.8-rc.1
# ... edit the rc's notes, run the checks, push dev ...
git tag v0.2.8-rc.1 <the commit dev now points at>
```

**An rc does not move `main`.** It is an internal build: the pointer keeps naming what
the last final release shipped, exactly as `server.json` keeps naming that version.

**An rc does not touch `server.json`.** The manifest keeps naming the newest
final release, because the registry entry and `:latest` are what users install
and neither moves for an internal build. `prepare-release` therefore writes the
heading and leaves the manifest alone, and both guards below reject a manifest
that was bumped by an rc anyway.

The rc section keeps the full list of what went into it. The final release of
the same version is cut afterward from whatever Unreleased notes accumulated
(fixes found by testing the rc), so `v0.2.8` may follow `v0.2.8-rc.2` — a final
release outranks any rc of the same base version.

## What enforces this

Two guards read the same two files and must agree. They disagreeing is a real
failure mode, not a hypothetical: with a bare `\d+\.\d+\.\d+` heading pattern,
`## v0.2.8-rc.1 — ...` parses as `0.2.8` in Go and the Go guard demands exactly
the manifest bump the Python guard forbids.

- `scripts/release_metadata.py` (`make check-release`, run by all three
  workflows) — pins each heading whole, including its date, so an rc can never
  be read as the final version before it.
- `internal/mcp/version_test.go` `TestServerJSONMatchesChangelog` — the local
  twin that runs on every `go test ./...`. It compares against the newest
  **final** heading and skips pre-releases.
- `scripts/release_metadata_test.py` — self-check for the rc rule; run it after
  touching the script.
- `.github/workflows/publish-mcp-registry.yml` — builds the image under its rc
  version, and skips the registry login/publish for `-rc.` tags.
- `.github/workflows/release.yml` — marks `-rc.` tags as GitHub pre-releases.

Versions are `vMAJOR.MINOR.PATCH` or `vMAJOR.MINOR.PATCH-rc.N`. Other suffixes
(`-beta.1`, `-1`) are rejected by design: add one only with a matching rule for
what it means to the registry and to `latest`.
