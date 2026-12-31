# eLabFTW API v2: Measured Reference (observation log)

> **This is not a full API reference.** For the complete endpoint list, see the official docs
> ([doc.elabftw.net/api.html](https://doc.elabftw.net/api.html)). This file records only the
> *measured, non-obvious* behaviours that elport depends on.

- **Nature**: a living reference. It records **observations of the external world that is eLabFTW**. Re-acquiring
  these facts requires hitting a live server, so they are kept as settled findings. **Update it only when the
  pinned contract image changes**: all live checks now run on the ephemeral local container on `127.0.0.1`
  (`testdata/contract/elab-container.sh`, see § Local contract container); no external instance is used. The "measured
  demo X.Y.Z" notes below are historical attributions to demo.elabftw.net, kept as recorded.
- **What it is not**: not elport's own design rationale (preserved in [DESIGN.md on the `python` branch](https://github.com/youthesame/elport/blob/python/docs/DESIGN.md)); not the behavioral contract
  (that is the **tests**). It holds only "how eLabFTW actually behaves."
- **Observation environment**: unless noted, "measured" means confirmed on **demo.elabftw.net 5.6.12
  (2026-08-07..08)**. Base URL is `{base_url}/api/v2`. **Each fact names the demo version it was measured on**
  (see § Version-specific).

---

## Authentication

- HTTP header **`Authorization: <api_key>`** (raw key, no prefix). When sending JSON, also set
  `Content-Type: application/json`.

## Get / create / update entities and user

- Get: `GET /api/v2/{entity}/{id}`. `{entity}` is `experiments` | `items`.
  - **Returns both `body` (stored as saved: md or html) and `body_html` (always rendered HTML)** → pull can
    recover `body` (raw source, not run through `markdownify`), avoiding `elab-doc-sync`'s lossy round-trip.
- Create: `POST /api/v2/{entity}` (created with empty body). **The server assigns the ID**, returned at the end of
  the `Location` header (e.g. `/api/v2/experiments/42`) or as JSON `id`. **`id` is never client-generated; it
  is always the server-assigned value.**
- Update: `PATCH /api/v2/{entity}/{id}` (JSON: `title`/`body`/`content_type`, etc.).
  - **Returns the stored entity** (measured demo 6.0.5, 2026-10-02: identical, body and all keys, to an
    immediate `GET`, including normalized bodies and metadata/permission changes; empty body comes back `null`).
- User: `GET /api/v2/users/me` (`team` = active team ID, `teams`).
- List: `GET /api/v2/{entity}?scope=&limit=&offset=` (`scope` 1 = own, 2 = team, 3 = everything). Each row
  carries `created_at` (`"2026-11-02 14:55:13"`, server time), the editable `date` (`"YYYY-MM-DD"`, present on
  both `experiments` and `items`), and the owner as `userid` / `fullname` (measured demo 6.0.9, 2026-11-03:
  `scope=1` returned only the key owner's rows, `scope=2` every author in the active team).
  - Ordering and filters (measured demo 6.0.9, 2026-11-13): `order=` with `sort=asc|desc`. Measured to sort:
    `comment`, `lastchange`, `title`, `id`, `date`, `user`; openapi also lists `cat`, `customid`, `rating`,
    `status` (not measured). Without `sort` the API returns `desc`, **not** the user's Web UI `sort`/`orderby`
    preference (flipping it to `asc`/`title` left the API order unchanged). **An unknown `order` is ignored, not
    rejected.** `order=comment` sorts by `recent_comment` (when the latest comment was posted, `null` without one;
    editing a comment does not move it). **Posting a comment does not move `modified_at`**, so
    `order=lastchange` misses new comments.
    Rows carry no comment count (not even with `full=1`); the single-entity `GET` has a `comments` array.
  - `q` takes the Web UI's search syntax: `author:"Name"`, `category:"Title"`, `status:"Title"` narrow by name and
    combine. It also supports `title:"Term"`, `body:"Term"`, `date:YYYY-MM-DD..YYYY-MM-DD` / `date:>=YYYY-MM-DD`,
    `extrafield:"Key":"Val"`, and `AND`/`OR`/`NOT` (measured local contract container 6.0.9, 2026-12-31; identical
    grammar in 5.6.15). There is no `tag:` field (400); `tags[]=` narrows by tag, repeated tags must all match.

## Body normalization (the fact most directly tied to conflict detection)

**`body` is not fully verbatim.** The server normalizes the body on save. **What you send ≠ what is stored.** This
is the reason base must be "what the server returns after save," not "what was sent."

Normalization details (measured 2026-08-07/08, demo 5.6.12, `content_type:2`):

- Normalization happens **even in markdown mode** (it is not just an HTML-entities issue).
- `<img src="fig1.png" width="80%">` gets `alt="fig1.png"` auto-added, and the newline before `</figure>` was
  removed (likely HTMLPurifier).
- `&` inside attribute URLs is **escaped to `&amp;`** → reverse transclusion must **HTML-unescape** before parsing
  URLs.
- **One newline is appended to the end of the body on every save, and re-sending the normalized body does not
  converge** (observed `\n`→`\n\n`→`\n\n\n` over 3 round-trips). The strategy of "pull the normalized form locally
  to make them match" does not hold (the reason local-base is kept separate from remote-base).
- `GET` between saves is **stable** (returns the same body). Comparison against remote-base relies on this
  stability.
- **CRLF is normalized to LF on save** (`\r\n` sent → `\n` returned). Compare local↔remote independently of line
  endings.
- **A Markdown `<URL>` angle-bracket link target is stripped as a tag** (measured 2026-08-08). push should replace
  the whole local `<PATH>` and send a bare URL in the body.
- **This HTML normalization reaches inside code fences too** (measured 2026-08-08: `<figure 1.csv>` inside a fence
  was rewritten to `<figure>` + `</figure>`). The tool cannot prevent it, but remote↔remote-base comparison is
  same-form, so it does not cause false conflicts.
- `content_type` **does not revert on a body-only PATCH** (stays 2).
- **HTML comments survive in `body` but not in `body_html`** (measured demo 6.0.8, 2026-10-18: standalone, inline,
  and multi-line `<!-- -->` all kept verbatim in the stored `body` and in its revision, all dropped from
  `body_html`). The Web UI's rendered view hides them, but its **Markdown editor shows them verbatim**, so a
  comment is not a hidden place for tool state: a user sees it and may delete it.

## content_type and known bug #6416

- `content_type`: **`1 = HTML`, `2 = Markdown`**
  ([apidoc v2](https://github.com/elabftw/elabftw/blob/master/apidoc/v2/README.md)).
- **Known bug #6416 (reported in 5.3.11)**: at the time, sending `content_type:2` via the API was ignored and the
  mode followed the account setting `use_markdown` ([issue #6416](https://github.com/elabftw/elabftw/issues/6416)).
  The bug was in the create (POST) default.
- **Fixed**: closed by commit `1ef3de57` on 2026-02-04. **5.5.3 (2026-03-16) includes this fix.** So **5.5.3+
  respects `content_type:2`.** Only the older 5.3.11..5.5.2 range is affected.
- **Measured (5.6.12)**: even on a `use_markdown:0` account, sending `content_type:2` via `PATCH` kept it **as 2 and
  rendered markdown** (`#`→`<h1>`, etc.).
  → Policy: elport sends `content_type:2` and **verifies `content_type == 2` after push**. On old (still-buggy)
  instances it will not become 2, so abort and advise only in that case.
- **6.x does not render raw HTML in a Markdown body** (measured demo 6.0.9, 2026-11-09). `<figure>`, `<img>`,
  `<p>`, `<table>`, and inline `<b>` were all dropped from `body_html`, which the Web UI shows. The stored `body`
  keeps them. Upstream closed the report ([#7583](https://github.com/elabftw/elabftw/issues/7583)) by disabling the
  editor switch on a non-empty entry ([#7708](https://github.com/elabftw/elabftw/pull/7708), a template change on
  master, in neither 6.0.9 nor 6.1.0-alpha2), not by rendering the HTML.
- **The API can switch `content_type` on a non-empty entity** (measured demo 6.0.9, 2026-11-09 & 2026-11-25). `PATCH`
  `{"content_type": 2}` then `1` on an HTML body took effect both times and left `body` unchanged. While it was 2,
  `body_html` was empty, so the Web UI showed no body at all. Back at 1 it showed again. A simultaneous
  `PATCH {"body": ..., "content_type": 1}` (2→1) or `PATCH {"body": ..., "content_type": 2}` (1→2) also succeeds
  (200) in one request, updates both `body` and `body_html` immediately, and matches an immediate `GET` byte-for-byte.
- **MathJax is enabled in both md/html modes** (inline `$`, block `$$`, AMS extensions.
  [issue #892](https://github.com/elabftw/elabftw/issues/892)). Measured (5.6.12): `$\eta = 1 - e^{-kt}$` passes
  through intact and is rendered client-side. Measured (demo 6.0.9, 2026-11-25, `/assets/main.bundle.js`): MathJax
  4.1.3 runs with `tex: {inlineMath: [["$","$"],["\\(","\\)"]], displayMath: [["$$","$$"],["\\[","\\]"]],
  processEscapes: true, tags: "ams", packages: ["base","ams","autoload"]}`, `ignoreHtmlClass: "mathjax-ignore"`,
  and default `skipHtmlTags` (`script`, `noscript`, `style`, `textarea`, `pre`, `code`, `math`, `select`, `option`,
  `mjx-container`).
- **6.x Markdown mode does not protect inline `$...$` math or HTML tags** (measured demo 6.0.9, 2026-11-23).
  `Tools::md2html()` runs `League\CommonMark` with Core + GFM + `DisplayMathExtension` and `'html_input' => 'strip'`.
  Block `$$...$$` (`aligned`, `bmatrix`) survives, while inline `$a*b*c$` becomes `$a<em>b</em>c$` and `$\{x\}$`
  loses its backslashes (`${x}$`). `<sub>`, `<sup>`, `<br>` inside table cells, and `<details>` are stripped from
  `body_html` (an unseparated `<details>` block can swallow following lines as an HTML block).
- **6.x HTML mode (`content_type: 1`) preserves figures, TeX math, and code blocks, and converges on re-PATCH**
  (measured demo 6.0.9, 2026-11-23 & 2026-11-25). Through `Filter::body()`, `<figure>`, `<img width="80%">`,
  `<img style="width:50%;">`, `<img width="300">`, `<figcaption>`, `<s>`, `<sub>`, `<sup>`, `<details><summary>`,
  table `colspan`/`rowspan`/`<br>`/`style="text-align:right;"`, `<a href="#...">`, inline `$a*b*c$`/`$\{x\}$`/`$a < b$`
  (escaped to `&lt;`)/escaped `\$100`, block `$$...$$`, and `<pre class="language-python"><code>` all survive;
  `body_html` equals `body`, and re-PATCHing the stored HTML body returns the exact same bytes (no trailing newline
  growth). Dropped by `Filter::body()` in `content_type: 1`: `<thead>`/`<tbody>`, `<input type="checkbox">` (tasklist
  checkboxes), `<del>` (use `<s>` instead), `id` attributes on headings/`<sup>`/`<li>`, `<section>` wrappers,
  table `align` attributes, and HTML comments (`<!-- ... -->`, unlike `content_type: 2`); `img alt` is overwritten
  with the URL basename. Dangerous HTML and URLs (`<script>`, `<iframe>`, `<svg>`, `onerror`/`onclick`,
  `javascript:`/`data:`/`vbscript:` hrefs, `style="background:url(javascript:...)"`) are stripped. A freshly `POST`ed
  entity has `body: null`, whereas `PATCH {"body": "", "content_type": 1}` stores and returns `body: ""` (string).
  Saving in TinyMCE preserves all of those elements (collapsing newlines inside `<p>` to spaces,
  reformatting HTML whitespace across the body, and rewriting a drag-resized `width="80%"` to pixel
  `width`/`height` attributes while keeping `<figure>` and `<figcaption>` intact).

## File uploads

- `POST /api/v2/{entity}/{id}/uploads`, **multipart/form-data** (field `file`, optional `comment`). This request
  does not set `Content-Type: application/json` (only `Authorization`). 201 on success, `Location:
  .../uploads/{id}`.
- List: `GET /api/v2/{entity}/{id}/uploads` → each element (example measured values):
  - `real_name`: `"data.csv"` (= the upload basename. **Japanese, spaces, and parentheses are preserved verbatim**
    [measured: `図 1 (テスト).png` round-trips verbatim]. percent-encode required when placing into the download
    URL `name=`). Characters a Markdown link cannot carry are stored verbatim too [measured demo 6.0.9,
    2026-11-21: `x<y>.txt`, `a?b.txt`, `` `t`.txt ``, `#h.txt`, ` pad .txt`, `ratio:1.png`].
  - `long_name`: `"6f/6f177360-...-...csv"` … **contains `/` due to subdirectory sharding**. percent-encode
    required when placing into the download URL `f=`.
  - `storage`: `1`, `filesize`: `18`
  - `hash`: `"12cd...bf2"`, `hash_algorithm`: `"sha256"` … **a comparable sha256**. It **matched exactly** a local
    sha256 (usable for dedup).
- **Display URL embedded in the body**: `{base_url}/app/download.php?f={long_name}&name={real_name}&storage={storage}`.
  This is **for a user viewing in a browser (Cookie session)**. It is **not authenticated by the API key
  (`Authorization`)** (measured: with or without the key, a login-page HTML is returned). Embed it in the body, but
  elport cannot use it for its own downloads.
- **For elport's own file retrieval during pull**: `GET /api/v2/{entity}/{id}/uploads/{upload_id}?format=binary`.
  This **returns the real binary with the API key** (measured: got `text/csv` content). Reverse transclusion
  downloads use this.
- Delete: `DELETE /api/v2/{entity}/{id}/uploads/{upload_id}` (not used by push). Soft-deletes to `state: 3`
  (measured demo 6.0.9, 2026-11-23).
- Archive / replace (measured demo 6.0.9, 2026-11-23): `PATCH .../uploads/{id}` with `{"action": "archive"}` moves
  an upload to `state: 2` (hidden from default `GET .../uploads` and embedded `uploads`, queryable via
  `GET .../uploads?state=2` and readable via `?format=binary`); `POST .../uploads/{id}` with form field
  `action=replace` archives the previous row and creates a new active row.

## Bodies written in the Web UI (measured demo 6.0.9, 2026-11-09)

- **The Web UI writes relative URLs.** The rich text editor (TinyMCE) runs with `relative_urls: true` and
  `document_base_url` set to the instance root, so it rewrites any URL on the same host to a relative one, such as
  `experiments.php?mode=view&id=19` or `database.php?mode=view&id=127`.
- **Two shapes of upload URL**, both relative:
  - "Insert in main text" on an attachment writes
    `app/download.php?name={real_name}&f={long_name}&storage={storage}`, percent-encoded. The Markdown editor
    wraps it as `![image](…)`. The rich text editor writes an `<img>` and copies the URL into its `alt`. The
    button is disabled for an attachment that is not an image.
  - Pasting an image into the rich text editor uploads it and writes `app/download.php?f={long_name}`, with `f`
    alone and not percent-encoded. Pasting an image into the Markdown editor uploads nothing.
- **Text pasted from Word** keeps its `class`, `lang`, and `mso-*` styles in the editor. On save the server drops
  `class`, `lang`, `mso-*`, and `background` (so highlighting is lost), and keeps `font-family`, `color`, `width`,
  `border`, and `margin-left`. A Word numbered list arrives as `<p>` paragraphs that start with "1.", not as `<ol>`.
- **A drawing** ("Draw something") is saved as an attachment and leaves the body alone. The Chemical Structure
  Editor adds to the compounds database. A compound is tied to an entity through `compounds_links` (with
  `smiles`), outside the body.
- **`GET /api/v2/{entity}/{id}` embeds `uploads` and `compounds_links`** (measured demo 6.0.9, 2026-11-09). The
  embedded `uploads` equals `GET .../uploads` field for field, and each `compounds_links` entry is the full
  compound row (`id`, `name`, `smiles`, …). Linking is `POST .../compounds_links/{compound_id}` with a JSON body.

## Tags / categories / metadata

- Add tag: `POST /api/v2/{entity}/{id}/tags` (JSON `{"tag": "<name>"}`; a non-existent one is auto-created).
  Measured 201; the current demo joins tag names with `|` in `"tags":"CRISPR|PCR|RNA"`, while `tags_id` remains
  comma-joined. A tag may itself contain `,` ("1,2-dichloroethane"), so the joined string cannot be split
  safely; `tags_decoded` lists them as `[{"id", "tag", "is_favorite"}]` in both `GET /{entity}/{id}` and
  search rows (measured demo 6.0.9, 2026-11-10). elport reads `tags_decoded` and splits `tags` on `|` or `,`
  only without it. **Add-only** (delete via Web UI).
- Metadata: `PATCH` with `{"metadata": "<JSON string>"}`. **Any top-level key is shown to users** (measured demo
  6.0.8, 2026-10-18: `{"elport": {"base": …}}` rendered under "Custom fields" on the entity page), so metadata is
  not a hidden place for tool state either.
- Category: `PATCH` with `category` (ID). Resolve name→ID via
  `GET /api/v2/teams/{team_id}/experiments_categories` for experiments or
  `GET /api/v2/teams/{team_id}/resources_categories` for items, reading the `{id, title}` list and matching on
  `title`. The `items_types` submodel returns 400 on the current instance. No auto-creation.
- Entity status is a team-scoped catalog read from `experiments_status` for experiments or `items_status` for
  items, matching the returned `{id, title}` entries. Setting uses `PATCH` with `{"status": <id>}`. A bad ID 500s
  because of the foreign-key constraint, while a name string is ignored, so elport resolves and validates names and
  IDs locally against existing entries. No auto-creation.
- Date (measured local contract container 6.0.9, 2026-12-27): present on **both `experiments` and `items`** in
  single-entity `GET`, `PATCH` responses, and list rows as a `"YYYY-MM-DD"` string (defaulting on creation to the
  server's current date, matching the date prefix of `created_at`). `GET /api/v2/{entity}?order=date&sort=asc|desc`
  sorts by `date` on both `experiments` and `items`.
  - **`POST /api/v2/{entity}` silently ignores `date`** (returns 201 with today's server date even for valid or
    invalid `date` values); setting `date` requires `PATCH`.
  - **`PATCH /api/v2/{entity}/{id}`** accepts `{"date": "YYYY-MM-DD"}` standalone or combined atomically with
    `title`/`body`/`content_type` (200, returned in the `PATCH` response and identical on immediate `GET`).
    Changing `date` advances `modified_at` and leaves `body` and `content_type` untouched (including in Markdown
    `content_type: 2`, with no body normalization); patching the existing `date` leaves `modified_at` unchanged.
  - **No API-layer format validation (passes through to MySQL strict-mode `DATE`)**: MySQL silently normalizes
    `"2026/08/15"` → `"2026-08-15"`, `"2026-8-5"` → `"2026-08-05"`, `"2026-08-15 14:30:00"` → `"2026-08-15"`,
    `" 2026-08-15 "` → `"2026-08-15"`, and integer `20260815` → `"2026-08-15"` (all 200). Invalid or empty
    values (`"2026-02-30"`, `"2026-02-29"`, `"2026-13-01"`, `"2026-08-15T14:30:00Z"`, `"0000-00-00"`, `""`,
    `null`, `"not-a-date"`) fail with **HTTP 500** (MySQL error `1292: Incorrect date value ... for column 'date'`,
    leaving stored `date` unchanged; `null` is coerced to `""` and cannot clear `date`). Clients must validate
    strict `YYYY-MM-DD` calendar dates locally before sending.

## Comments (measured 5.6.12, 2026-08-11)

- **Full CRUD** on `{entity}/{id}/comments`:
  - Create: `POST .../comments` (JSON `{"comment": "..."}`) → **201**, `Location: .../comments/{cid}`.
  - List: `GET .../comments` → `[{id, created_at, modified_at, item_id, comment, userid, immutable,
    fullname, firstname, lastname, orcid, email}, …]` (author info embedded; `modified_at` reflects edits).
  - Edit: `PATCH .../comments/{cid}` (JSON `{"comment": "..."}`) → **200**.
  - Delete: `DELETE .../comments/{cid}` → **204**.
  - Note: the sub-id is server-assigned and **not 1-based per entity** (measured first comment got id 5). Read it
    from the POST `Location` / the GET list; do not assume `{id}/comments/1`.
- **No bulk read of comments** (measured demo 6.0.9, 2026-11-17): list rows carry only `recent_comment`, even with
  `full=1`; `GET /reports` answers `json (not implemented)` and its `csv` is Admin-only (403), with usage counts, not
  comments; `/audit_logs` is Sysadmin-only and absent on the demo (400 invalid endpoint); `/exports` builds a file
  on the server. Counting comments takes one `GET .../comments` per entity (median ~0.5 s on the demo). Rows whose
  `recent_comment` is `null` or older than a date have no comment posted since then, so they can be skipped.
  `recent_comment` is the newest remaining comment's `created_at`: deleting the newest moves it back, deleting an
  older one leaves it unchanged.
- **Comments are out-of-sync data → do not embed in the body** (AGENTS.md invariant). Surface in the terminal.

## Steps (task checklist; measured 5.6.12, 2026-08-11)

- **Full CRUD** on `{entity}/{id}/steps`:
  - Create: `POST .../steps` (JSON `{"body": "..."}`) → **201**. `ordering` is **auto-assigned** (1, 2, …).
  - List: `GET .../steps` → `[{id, body, finished, finished_time, ordering}, …]`.
  - Mark done: `PATCH .../steps/{sid}` (JSON `{"action": "finish"}`) → **200**, sets `finished:1` +
    `finished_time` timestamp. (Also editable via `{"body": "..."}` → 200.)
  - Delete: `DELETE .../steps/{sid}` → **204**.

## Links (one-way, with a reverse view; measured 5.6.12, 2026-08-11)

- `POST .../items_links/{itemid}` and `POST .../experiments_links/{expid}` create a link; `DELETE` the same path
  removes it (**204**).
- **Trap: `Content-Type: application/json` is mandatory even with an empty body.** Without it → **400 "Incorrect
  content-type header."** (Sending `-d '{}'` with the header → 201.)
- On `GET {entity}/{id}` the links come back expanded under `items_links[]` / `experiments_links[]` (each with
  `title`, `category_title`, …). A self-link (exp→itself) is rejected (400).
- **A link is one-way; the same `GET` also embeds the reverse side** (measured demo 6.0.9, 2026-11-12). After
  A→B, B's `experiments_links`/`items_links` stay empty, and B lists A under `related_experiments_links[]` /
  `related_items_links[]` (keyed by A's entity type). Each entry has `entityid`, `type`, `title`, `page`,
  `link_state`, category and status fields; forward entries also carry `elabid`, reverse ones do not. Deleting
  a target removes it from both lists.

## Lock (measured 6.0.8, 2026-10-17)

- `PATCH {entity}/{id}` with `{"action":"lock"}` → 200 (toggles the lock).
- `GET {entity}/{id}` reports it as `locked` (`0`/`1`), `locked_at`, `lockedby` (user id); unlocked →
  `0`, `null`, `null`. Also returned: `timestamped`, `timestamped_at`, `timestampedby`.
- **A timestamp does not lock** (measured 6.0.8, 2026-10-18): `PATCH` `{"action":"timestamp"}` → 200 sets
  `timestamped`/`timestamped_at`/`timestampedby`, but `locked` stays `0` and a later body `PATCH` → 200 changes
  the body. The timestamp archive does not appear in `GET .../uploads`.
- Entity pages (measured 6.0.8, 2026-10-17, unauthenticated route check): experiments are
  `experiments.php?mode=view&id=`, items are **`database.php`**`?mode=view&id=` (`items.php` is 404).
- **Trap: the lock does not stop the owner's API writes.** A body `PATCH` on an entity the same user locked →
  **200**, body changed, with a changelog entry (confirmed in both `content_type: 2` and `content_type: 1`, demo
  6.0.9, 2026-11-25). A lock-aware client must refuse on its own.

## Permissions (canread / canwrite; measured 5.6.12, 2026-08-11)

- Each entity has `canread` / `canwrite`, each split into **a base level (integer) + an explicit JSON allow-list**.
- **Base level**: set via `PATCH` `{"canread_base": N}` / `{"canwrite_base": N}` (→ 200, reflected immediately).
  The GET also returns a `*_base_human` label (measured exactly):

  | N | `canread_base_human` |
  |---|---|
  | 10 | Only owner |
  | 20 | Only owner and admins |
  | 30 | Only members of the team |
  | 40 | Everyone with an account |
  | 50 | Everyone including anonymous users |

  `canwrite_base` uses the same integers (measured 10 → "Only owner").
- **Explicit allow-list**: `canread` / `canwrite` accept a **JSON *string*** like
  `"{\"teams\":[3],\"users\":[],\"teamgroups\":[]}"` (reflected on GET).
- User defaults (from `GET /users/me`): `default_read_base` / `default_write_base` (measured 30 / 20), the base
  applied to newly created entities.
- GET also exposes `canread_is_immutable` / `canwrite_is_immutable` and `canread_base_is_immutable`-style flags
  (an admin may lock permissions; a PATCH would then be refused, though not observed as locked on demo).
- **Security-critical → apply only when declared.** If elport syncs permissions, act **only when the front matter
  carries `read:`/`write:`**; never touch permissions otherwise (a routine push must not silently revert an
  intentional Web-UI change).

## Revisions (body version history)

- **Retrievable, as measured** (opposite of the old assumption):
  - List: `GET /api/v2/{entity}/{id}/revisions` → `[{id, content_type, created_at, fullname}, …]`
  - Individual: `GET /api/v2/{entity}/{id}/revisions/{rev_id}` → **returns that version's `body`**.
- **base is still kept locally.** Not because it can't be fetched, but because there is **no information tying a
  revision to "my last push"** (ambiguous ancestor), so the 3-way merge ancestor cannot be auto-restored from
  revisions. Revisions are a **read-only aid** (browsing history, comparison material for manual merges).
- **Revisions are not created on every save** (measured: only 2 for 5 PATCHes; thinned by diff-size/interval
  thresholds). There is **no guarantee every recent push survives**, so Web-UI recovery is a "last resort," not a
  substitute for conflict detection.
- **A revision's `content_type` is unreliable** (measured demo 6.0.8, 2026-10-18: a revision of a
  `content_type:2` body was listed as `1`). Read only the revision's `body`.

---

## Measured summary (demo.elabftw.net 5.6.12, 2026-08-07/08)

| Item | Result |
|---|---|
| Does `content_type:2` work (#6416) | **Resolved.** Kept as 2 and rendered markdown even with `use_markdown:0` |
| `<figure>` / `$...$` preservation | Kept as raw HTML in `body_html` / math passes through (6.0.9 drops all raw HTML from a Markdown `body_html`; see § content_type) |
| `body` round-trip | Raw source recoverable, but the **server normalizes** (`alt` added, newline removed, `&amp;`). **Happens in md mode too.** **Appends a trailing newline each save; re-sending does not converge.** GET between saves is stable |
| upload hash | Returns `hash` + `hash_algorithm:"sha256"`, matches local sha256 |
| `long_name` shape | Contains `/` (percent-encode required) |
| download.php auth | **Not possible with the API key** (login page). pull uses the `?format=binary` API |
| id assignment | POST returns the assigned ID via `Location` |
| category resolution | Resolve `{id,title}` from `GET /teams/{id}/experiments_categories` by title match |
| tags | Added via POST, reflected in `tags`/`tags_id` (add-only) |
| comments | **Full CRUD** (POST 201 / GET / PATCH 200 / DELETE 204); sub-id server-assigned, not 1-based |
| steps | **Full CRUD**; `ordering` auto-assigned; `{"action":"finish"}` sets `finished`+`finished_time` |
| links | `POST`/`DELETE .../items_links/{id}` & `.../experiments_links/{id}`; **`Content-Type: application/json` required even when empty** |
| permissions | `canread_base`/`canwrite_base` (10/20/30/40/50) PATCH → 200 + `*_base_human` label; explicit allow-list via JSON-string `canread`/`canwrite` |
| revision retrieval | Both list and individual body are **retrievable** (opposite of old assumption) |
| revision creation frequency | **Not every save** (2 for 5 PATCHes) |
| re-upload of same name | Old entry remains; **both coexist as `state:1`** (no auto-archive) |
| Japanese file names | Preserved verbatim in `real_name` (`図 1 (テスト).png`); round-trips via the binary API |
| CRLF | **Normalized to LF** on save |
| `content_type` persistence | **Stays 2** on a body-only PATCH |

---

## Version-specific / to confirm

**User's real instance = eLabFTW 5.6.15**:

- **#6416 is resolved** (5.5.3 and later include fix commit `1ef3de57`). `content_type:2` can be assumed to work;
  push's `content_type == 2` check aborts if it does not.
- **`<figure>` rendering**: raw-HTML preservation in `body_html` confirmed on demo 5.6.12; 5.6.15 presumed the
  same path. Upgrading to 6.x hides it (see § content_type).
- **Revision GET**: confirmed retrievable on demo 5.6.12. Whether 5.6.15 supports it need only be checked if you
  implement the read-only revision aid (not needed for MVP core behavior).
- **Tag deletion API**: MVP is add-only. If you later delete, confirm feasibility of `DELETE .../tags/{id}` etc.

**Note**: version-dependent behavior is confirmed on the pinned local contract container (historically on the
public demo); it is not verified on the real instance, which is never used for checks. Re-measure when the pinned
image in `testdata/contract/images.env` changes.

---

## Reference links

- eLabFTW API: <https://doc.elabftw.net/api.html> / <https://doc.elabftw.net/api/elabapi-html/>
- content_type bug: <https://github.com/elabftw/elabftw/issues/6416>
- History of revisions being non-public: <https://github.com/elabftw/elabftw/discussions/5221>
- Math in Markdown: <https://github.com/elabftw/elabftw/issues/892>
- changelog: <https://doc.elabftw.net/changelog.html>

## Local contract container

- `testdata/contract/elab-container.sh up | down | exec <cmd...> | run <cmd...>` boots a throwaway eLabFTW 6.0.9 + MySQL 8.4 (pinned
  OCI digests in `testdata/contract/images.env`) on Apple `container` (macOS) or `docker compose` (Linux, CI), bound to
  `https://127.0.0.1:${ELAB_PORT:-3149}` only. It serves HTTPS with an ephemeral self-signed certificate for
  `IP:127.0.0.1`, so elport keeps `https://` and the default `verify_ssl = true`.
- `exec` runs a command with the same exported contract environment against an already-started container without tearing
  it down (used by CI's throwaway runner to overlap `up` with `go test -c`). `run` seeds `testdata/contract/seed.yml` (team "Contract Lab", users `owner` and `peer` with fixed test-only API
  keys, categories `Synthesis`/`Analysis`, statuses `Running`/`Completed`), exports `ELPORT_CONTRACT_URL`,
  `ELPORT_CONTRACT_OWNER_KEY`, `ELPORT_CONTRACT_PEER_KEY`, and `SSL_CERT_FILE`, runs the command, and always tears
  everything down (containers, network, certificate):

  ```sh
  testdata/contract/elab-container.sh run go test -v -race -count=1 -run TestLiveContract ./internal/cli
  ```

- `TestLiveContract` (`internal/cli/contract_live_test.go`) skips without `ELPORT_CONTRACT_URL` and refuses any URL
  other than `https://127.0.0.1:<port>`. It pins the upstream traps elport relies on (fresh `POST` defaults, owner
  `PATCH` on a locked entity) and runs real `elport` workflows end to end (locks, catalogs, attachments, clone/pull,
  `format: html` publish through `Filter::body()`, conflicts).
- Never point live checks at, or write to, any external instance (the public demo included).
