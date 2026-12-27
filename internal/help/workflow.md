# Workflow

A document maps to one entity, and the local file is the source of truth. push overwrites the remote body, after
checking that nobody changed it since your last sync.
The first push of a document without `id:` creates the entity and writes `id:` into the front matter; if `id:`
later goes missing, push refuses to create a duplicate until you restore it or delete the base it names.

## The loop

```sh
elport status        # what would sync, and the entity's mode; sends nothing
elport diff          # local against remote, in source form; sends nothing
elport diff --base   # what you changed since the last sync
elport push -n       # the uploads, the path-to-URL plan, and why push would stop; sends nothing and skips prompts
elport push
```

On a directory, these commands act on every document under it and print one line each. push, pull, fetch,
status, and diff exit with 1 if any document failed.

`local: clean` means the body is unchanged since the last sync; local changes to attachments, metadata, tags, permissions, or format are reported separately by `status`.

## When the remote changed

If someone edited the entity in the Web UI since your last sync, push stops and writes two files beside the
document: `<name>.base.md`, the last synced version, and `<name>.remote.md`, the current remote. pull does the same
when the document has edits you have not pushed (`push -n` writes no sidecars, so run `elport pull` before `merge`
after a dry-run conflict). Then:

```sh
elport merge         # 3-way merge into the document; needs git
# resolve any <<<<<<< and >>>>>>> markers; push refuses a body that still has them
elport push
```

elport keeps no history of its own. To keep one, `git init` your documents folder.

## HTML and Markdown modes

Both HTML and Markdown entities sync bidirectionally with `push`, `pull`, `clone`, `diff`, and `merge`. Local working
copies are always `.md`.

- **Default**: new entities created with `elport new` or a first `elport push` default to HTML without writing `format:`
  into front matter. Existing entities without `format:` follow the server's mode; if the server mode changed externally
  from the recorded base, elport stops until you inspect with `elport diff` or set `format:` explicitly.
- **Switching modes**: add `format: html` or `format: markdown` explicitly and run `elport push`. elport checks for
  unpulled remote edits first and asks for confirmation on non-empty entities, or proceeds with `--yes` non-interactively.
- **Second machines**: when no local base exists, if your local `.md` renders equivalently to the remote body and
  matches its server attachments, `push` and `pull` adopt the base without rewriting your file or raising a conflict.

## pull and fetch

- pull brings down the body and metadata, reverse-converts HTML back to `.md` while preserving unchanged local blocks,
  and downloads the files the body shows. An attachment added in the Web UI comes down by its base name into the
  document directory.
- fetch downloads every attachment, shown in the body or not, and never touches the body or the base. A local file
  that differs stays, and the remote copy lands beside it as `<name>.remote`.
- Neither writes a hidden (dot-prefixed) attachment.
