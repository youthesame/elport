import Lean.Data.Json

/-!
# elport sync kernel

`step : State → Event → StepOut` is the pure functional twin of one Document under
`sync.Push`, `sync.Pull`, and `sync.Merge` (`internal/sync/`), with the eLabFTW server, the Web UI,
the local state directory, and the sidecar files folded into one `State`.

Bodies are abstract symbols. Local Markdown bodies are `"v1"`, `"v2"`, `"v3"`, `"link_secret"`
(references the local file `secret.csv`), `""`, and the raw-HTML texts that `pull` reverses out of
HTML-looking remote bodies. Remote bodies append a rendering tag: `"v1|norm"` is the pushed
Markdown, `"v1|html"` the rendered HTML, and a `_url` suffix means `secret.csv` was replaced by its
download URL (the Attachment was approved), so the remote no longer holds a bare remote-linked path;
`"v1|html_raw"` is a pulled raw-HTML body pushed back with unescaped URLs (see `rawHtml`). Every
modeled remote body except `""` and the Web UI's own HTML embeds `fig.png`'s download URL
(`embedsFig`), so `Remote.fig` tracks whether `fig.png` is attached.

Every API call `push`/`pull` issue against eLabFTW is an `Effect`; `Effect.isWrite` marks the
calls that change the server. `Event.push` carries an optional `Fault` that the Go replay harness
injects into its fake API (failed upload, failed or lost PATCH, a concurrent Web UI edit between the
first GET and the pre-PATCH re-GET, also on an Entity the push has just created, or a lock right
after the PATCH).

`lake exe oracle` runs this file for the Go differential tests in
`internal/sync/lean_oracle_test.go`; `Elport/Theorems.lean` proves the safety properties.
-/

namespace Elport
open Lean

inductive Format where
  | omitted
  | markdown
  | html
deriving Repr, DecidableEq, ToJson, FromJson

inductive User where
  | owner
  | collab
deriving Repr, DecidableEq, ToJson, FromJson

/-- The local Document: front matter we model plus the body. `metaRev = n > 0` means
`category: Cat<n>`; `listed` means `attachments: [secret.csv]`; `order` is the front matter key
order (`frontmatter.Meta.Order`), which sidecars copy byte for byte. -/
structure Doc where
  body : String
  format : Format
  hasId : Bool
  listed : Bool
  metaRev : Nat
  order : List String
deriving Repr, DecidableEq, ToJson, FromJson

/-- `pending_publish` in the state file: an HTML publish or Markdown revert that may have
reached the server. -/
structure PendingPublish where
  targetCT : Nat
  user : User
  preBody : String
  preCT : Nat
deriving Repr, DecidableEq, ToJson, FromJson

/-- The state file of the current Entity on this machine. `contentType` 0 means the key is absent
(Stage 1 state); `metaRev` is the category in `meta_base`; `attFig`/`attSecret` are the
`attachment_urls` of the last HTML publish; `docLinks` summarises `doc_links` (see `linksOf`). -/
structure Saved where
  hasBase : Bool
  localBase : String
  remoteBase : String
  contentType : Nat
  metaRev : Nat
  pendingCreate : Bool
  bodySent : Bool
  pendingRemote : Option String
  rememberedSecret : Bool
  pendingPublish : Option PendingPublish
  attFig : Bool
  attSecret : Bool
  docLinks : String
deriving Repr, DecidableEq, ToJson, FromJson

/-- The current Entity on the server. `fig`/`secret` mean `fig.png`/`secret.csv` is attached to it. -/
structure Remote where
  present : Bool
  body : String
  locked : Bool
  isHtml : Bool
  owner : User
  metaRev : Nat
  fig : Bool
  secret : Bool
deriving Repr, DecidableEq, ToJson, FromJson

structure SidecarMeta where
  format : Format
  listed : Bool
  metaRev : Nat
  order : List String
deriving Repr, DecidableEq, ToJson, FromJson

/-- A sidecar file (`report.remote.md` / `report.base.md`); `meta = none` means it has no
front matter (the no-base `pull` sidecar). -/
structure Sidecar where
  body : String
  «meta» : Option SidecarMeta
deriving Repr, DecidableEq, ToJson, FromJson

structure State where
  doc : Doc
  user : User
  /-- some state file on this machine records this Document's path (#131) -/
  pathTracked : Bool
  saved : Saved
  remote : Remote
  remoteSidecar : Option Sidecar
  baseSidecar : Option Sidecar
  /-- `secret.csv` was ever uploaded to any Entity -/
  secretUploaded : Bool
  /-- the server creates new Entities in HTML mode (eLabFTW 6.x may) -/
  createHtml : Bool
deriving Repr, DecidableEq, ToJson, FromJson

inductive Fault where
  | none
  | uploadFails
  | patchFails
  | responseLost
  | concurrentEdit (body : String) (isHtml : Bool) (locked : Bool) (newOwner : User)
  | lockAfterPatch
deriving Repr, DecidableEq, ToJson, FromJson

inductive Event where
  | localEdit (body : String)
  | setFormat (format : Format)
  | setListed (listed : Bool)
  | stripLegacyContentType
  | switchMachine (user : User)
  | switchUser (user : User)
  | webEdit (body : String)
  | webEditMeta
  | webSetLock (locked : Bool)
  | webSetHtml (html : Bool)
  | webSetOwner (newOwner : User)
  | setCreateHtml (html : Bool)
  | push (force : Bool) (confirm : Option String) (fault : Fault)
  | pull
  | mergeResolved
  | stripId
  | restoreId
deriving Repr, DecidableEq, ToJson, FromJson

inductive Outcome where
  | ok
  | skipped
  | pushed
  | interrupted
  | conflict
  | conflictHtml
  | refusedLocked
  | refusedHtml
  | refusedModeMismatch
  | refusedPendingPublish
  | refusedNoBase
  | refusedSidecar
  | refusedTrackedPath
  | refusedEmptyBody
  | refusedConfirmMismatch
  | pulled
  | pulledMeta
  | upToDate
  | noBaseConflict
  | refusedNoId
  | resolved
  | refusedNoConflict
  | refusedHtmlMerge
deriving Repr, DecidableEq, ToJson, FromJson

/-- API calls to eLabFTW, in issue order. -/
inductive Effect where
  | getEntity
  | createEntity
  | uploadRegular
  | uploadSecret
  | patchEntity (contentType : Nat) (body : String)
deriving Repr, DecidableEq, ToJson, FromJson

def Effect.isWrite : Effect → Bool
  | .getEntity => false
  | _ => true

structure StepOut where
  state : State
  outcome : Outcome
  effects : List Effect
deriving Repr, DecidableEq, ToJson, FromJson

def Saved.empty : Saved :=
  { hasBase := false, localBase := "", remoteBase := "", contentType := 0, metaRev := 0,
    pendingCreate := false, bodySent := false, pendingRemote := none, rememberedSecret := false,
    pendingPublish := none, attFig := false, attSecret := false, docLinks := "" }

def State.init : State :=
  { doc := { body := "v1", format := .omitted, hasId := false, listed := false, metaRev := 0,
             order := ["title"] },
    user := .owner, pathTracked := false, saved := Saved.empty,
    remote := { present := false, body := "", locked := false, isHtml := false, owner := .owner,
                metaRev := 0, fig := false, secret := false },
    remoteSidecar := none, baseSidecar := none, secretUploaded := false, createHtml := false }

/-! ## Body symbols (checked against `transclude`, `plan`, and `render` by the Go replay) -/

/-- A raw-HTML local body (pulled from an HTML-looking remote) is sent as is, with its local paths
replaced by download URLs that are not HTML-escaped (`&`, not the `&amp;` that rendering emits). -/
def rawHtml (b : String) (url : Bool) : String :=
  match b with
  | "v1|html" => "v1|html_raw"
  | "v2|html" => "v2|html_raw"
  | "v3|html" => "v3|html_raw"
  | "link_secret|html" => if url then "link_secret|html_raw_url" else "link_secret|html_raw"
  | b => b

/-- Markdown push of a local body; `url` = `secret.csv` approved and replaced by its URL. -/
def norm (b : String) (url : Bool) : String :=
  match b with
  | "v1" => "v1|norm"
  | "v2" => "v2|norm"
  | "v3" => "v3|norm"
  | "link_secret" => if url then "link_secret|norm_url" else "link_secret|norm"
  | b => rawHtml b url

/-- HTML publish (`render.MarkdownToHTML`) of a local body. -/
def htmlNorm (b : String) (url : Bool) : String :=
  match b with
  | "v1" => "v1|html"
  | "v2" => "v2|html"
  | "v3" => "v3|html"
  | "link_secret" => if url then "link_secret|html_url" else "link_secret|html"
  | b => rawHtml b url

/-- `transclude.Reverse` of a remote body back into a local Markdown body. -/
def reverse (b : String) : String :=
  match b with
  | "v1|norm" => "v1"
  | "v2|norm" => "v2"
  | "v3|norm" => "v3"
  | "link_secret|norm" | "link_secret|norm_url" => "link_secret"
  | "v1|html_raw" => "v1|html"
  | "v2|html_raw" => "v2|html"
  | "v3|html_raw" => "v3|html"
  | "link_secret|html_url" | "link_secret|html_raw" | "link_secret|html_raw_url" => "link_secret|html"
  | b => b

/-- `transclude.BarePathsForMode(body, ct)` contains `secret.csv`. -/
def bare (b : String) (ct : Nat) : Bool :=
  (b == "link_secret|norm" && ct != 1) || b == "link_secret|html" || b == "link_secret|html_raw"
    || (b == "bt_html_secret" && ct == 1)

/-- A remote body that embeds `fig.png`'s download URL (every modeled non-empty body except the
Web UI's own HTML). -/
def embedsFig (b : String) : Bool :=
  b != "" && b != "web_html_1" && b != "web_html_2" && b != "bt_html_secret"

def refsSecret (b : String) : Bool :=
  b == "link_secret" || b == "link_secret|html"

def refsFig (b : String) : Bool :=
  refsSecret b || b == "v1" || b == "v2" || b == "v3" || b == "v1|html" || b == "v2|html" || b == "v3|html"

def htmlRefs (b : String) : Bool :=
  b == "v1|html" || b == "v2|html" || b == "v3|html" || b == "link_secret|html"

/-- `writtenLinks`: which approved references (and in which syntax family) a push records. -/
def linksOf (b : String) (secretOk : Bool) : String :=
  let fam := if htmlRefs b then "html" else "markdown"
  let fig := if refsFig b then ["fig." ++ fam] else []
  let sec := if refsSecret b && secretOk then ["secret." ++ fam] else []
  String.intercalate "+" (fig ++ sec)

def savedBaseCT (ct : Nat) : Nat :=
  if ct == 1 || ct == 2 then ct else 2

def isRegHtml (sv : Saved) : Bool :=
  sv.hasBase && sv.contentType == 1

def isConfirmedMdBase (sv : Saved) : Bool :=
  sv.hasBase && !sv.pendingCreate && (sv.contentType == 2 || sv.contentType == 0)

def pendBare (sv : Saved) : Bool :=
  match sv.pendingRemote with
  | some p => bare p 2
  | none => false

/-! ## Front matter key order (`frontmatter.Meta.Set` / `Delete`) -/

def setKey (k : String) (ord : List String) : List String :=
  if ord.contains k then ord else ord ++ [k]

def delKey (k : String) (ord : List String) : List String :=
  ord.filter (· != k)

/-- The keys `Push` sets when it creates an Entity. -/
def createdOrder (ord : List String) : List String :=
  setKey "profile" (setKey "entity" (setKey "id" ord))

/-! ## What `Push` sees after `state.Load` and the first `GET` -/

/-- `hasRemote = false` is a Document without `id`: no state is loaded and no GET is made. -/
structure View where
  hasRemote : Bool
  body : String
  ct : Nat
  locked : Bool
  owner : User
  metaRev : Nat
  saved : Saved
deriving Repr, DecidableEq

def view (s : State) : View :=
  if s.doc.hasId then
    if s.remote.present then
      { hasRemote := true, body := s.remote.body, ct := if s.remote.isHtml then 1 else 2,
        locked := s.remote.locked, owner := s.remote.owner, metaRev := s.remote.metaRev,
        saved := s.saved }
    else
      { hasRemote := true, body := "", ct := 2, locked := false, owner := .owner, metaRev := 0,
        saved := s.saved }
  else
    { hasRemote := false, body := "", ct := 2, locked := false, owner := .owner, metaRev := 0,
      saved := Saved.empty }

/-- Remote sources that make `secret.csv` a remote-linked path (`remoteSourcesForPlan` plus the
persisted `remote_paths`). A Document without `id` creates a new Entity: nothing is linked. -/
def linked (v : View) : Bool :=
  v.saved.rememberedSecret || bare v.body v.ct || bare v.saved.remoteBase (savedBaseCT v.saved.contentType)
    || pendBare v.saved
    || (match v.saved.pendingPublish with
        | some pp => bare pp.preBody pp.preCT
        | none => false)

def isSecretRemoteLinked (s : State) : Bool :=
  linked (view s)

/-- `plan.ApproveFromLocalSources` approves `secret.csv`. -/
def secretApproved (s : State) (v : View) : Bool :=
  s.doc.listed || (refsSecret s.doc.body && !linked v)

def resuming (s : State) (sv : Saved) : Bool :=
  sv.hasBase && sv.pendingCreate && sv.bodySent && sv.pendingRemote.isNone && s.doc.format != .html
    && !isRegHtml sv && sv.pendingPublish.isNone

/-! ## Push decision (mode, ownership, HTML registration, pending publish) -/

structure Plan where
  target : Nat
  html : Bool
  needsPending : Bool
  adopting : Bool
deriving Repr, DecidableEq

inductive Decision where
  | refuse (o : Outcome)
  | go (p : Plan)
deriving Repr, DecidableEq

def mdPlan : Plan := { target := 2, html := false, needsPending := false, adopting := false }

def decideMode (s : State) (v : View) (confirm : Option String) : Decision :=
  let wantHtml := s.doc.format == .html
  let explicitMd := s.doc.format == .markdown
  let sv := v.saved
  let reg := isRegHtml sv
  let ok := confirm == some v.body
  let rest : Decision :=
    if reg && v.hasRemote && v.ct != 1 then
      if wantHtml && ok then .go { target := 1, html := true, needsPending := true, adopting := false }
      else if explicitMd && ok then .go { target := 2, html := true, needsPending := false, adopting := false }
      else .refuse .refusedModeMismatch
    else if wantHtml then
      if !v.hasRemote || (v.body == "" && !(sv.hasBase && sv.remoteBase != "") && !reg) then
        .go { target := 1, html := true, needsPending := true, adopting := false }
      else if v.ct != 1 then
        if !isConfirmedMdBase sv then .refuse .refusedNoBase
        else if v.body != sv.remoteBase then .refuse .conflictHtml
        else .go { target := 1, html := true, needsPending := true, adopting := false }
      else if reg then
        if v.body != sv.remoteBase && !ok then .refuse .conflictHtml
        else .go { target := 1, html := true, needsPending := false, adopting := false }
      else if v.owner == s.user && ok then
        .go { target := 1, html := true, needsPending := false, adopting := true }
      else .refuse .refusedHtml
    else if v.hasRemote && v.ct == 1 then
      if reg then
        if explicitMd then
          if v.body != sv.remoteBase && !ok then .refuse .conflictHtml
          else .go { target := 2, html := true, needsPending := true, adopting := false }
        else .refuse .refusedHtml
      else if v.body != "" then .refuse .refusedHtml
      else .go mdPlan
    else .go mdPlan
  match sv.pendingPublish with
  | some pp =>
    if !(v.hasRemote && v.body == pp.preBody && v.ct == pp.preCT) then
      if pp.user == s.user && ok
          && ((wantHtml && pp.targetCT == 1) || (explicitMd && pp.targetCT == 2)) then
        .go { target := pp.targetCT, html := true,
              needsPending := if pp.targetCT == 2 then v.ct == 1 else (v.ct != 1 || !reg),
              adopting := false }
      else .refuse .refusedPendingPublish
    else rest
  | none => rest

/-! ## Push -/

/-- The parts of `State` a push may change (the local body and format are not among them). -/
structure PushOut where
  hasId : Bool
  pathTracked : Bool
  saved : Saved
  remote : Remote
  remoteSidecar : Option Sidecar
  baseSidecar : Option Sidecar
  uploadedSecret : Bool
  outcome : Outcome
  effects : List Effect
deriving Repr, DecidableEq

def refuse (s : State) (o : Outcome) (effs : List Effect) : PushOut :=
  { hasId := s.doc.hasId, pathTracked := s.pathTracked, saved := s.saved, remote := s.remote,
    remoteSidecar := s.remoteSidecar, baseSidecar := s.baseSidecar, uploadedSecret := false,
    outcome := o, effects := effs }

def docMeta (s : State) : SidecarMeta :=
  { format := s.doc.format, listed := s.doc.listed, metaRev := s.doc.metaRev, order := s.doc.order }

/-- `rejectExistingSidecars`: an existing sidecar may only be rewritten with identical content. -/
def sidecarOk (cur : Option Sidecar) (new : Sidecar) : Bool :=
  match cur with
  | none => true
  | some c => c == new

/-- `raiseConflict`: write both sidecars and record `pending_remote`, or refuse. -/
def raiseConflict (s : State) (sv : Saved) (body : String) : Option (Saved × Sidecar × Sidecar) :=
  let rs : Sidecar := { body := reverse body, «meta» := some (docMeta s) }
  let bs : Sidecar := { body := sv.localBase, «meta» := some (docMeta s) }
  if sidecarOk s.remoteSidecar rs && sidecarOk s.baseSidecar bs then
    some ({ sv with pendingRemote := some body, rememberedSecret := sv.rememberedSecret || pendBare sv },
      rs, bs)
  else none

def conflictOut (s : State) (sv : Saved) (body : String) (base : PushOut) : PushOut :=
  match raiseConflict s sv body with
  | some (sv', rs, bs) =>
    { base with saved := sv', remoteSidecar := some rs, baseSidecar := some bs, outcome := .conflict }
  | none => { base with outcome := .refusedSidecar }

inductive Pre where
  | stop (r : PushOut)
  | go (v : View) (p : Plan)

/-- Every check `Push` makes before its first write. -/
def preflight (s : State) (force : Bool) (confirm : Option String) : Pre :=
  if !force && s.doc.body == "" then .stop (refuse s .refusedEmptyBody [])
  else if !s.doc.hasId && s.pathTracked then .stop (refuse s .refusedTrackedPath [])
  else
    let v := view s
    let g := if s.doc.hasId then [Effect.getEntity] else []
    if v.locked then .stop (refuse s .refusedLocked g)
    else
      match decideMode s v confirm with
      | .refuse o => .stop (refuse s o g)
      | .go p =>
        if p.html then
          if v.hasRemote && confirm.isSome && confirm != some v.body then
            .stop (refuse s .refusedConfirmMismatch g)
          else .go v p
        else if s.doc.hasId && !v.saved.hasBase && !force then .stop (refuse s .refusedNoBase g)
        else if v.hasRemote && v.saved.hasBase && !resuming s v.saved && v.body != v.saved.remoteBase
            && !force then
          .stop (conflictOut s v.saved v.body (refuse s .conflict g))
        else .go v p

def uploadEffects (fig secret : Bool) : List Effect :=
  (if fig then [Effect.uploadRegular] else []) ++ (if secret then [Effect.uploadSecret] else [])

def markCreated : Saved :=
  { Saved.empty with hasBase := true, pendingCreate := true }

/-- What `Push` has settled once the plan is approved, before its first write. -/
structure Ctx where
  creating : Bool
  lnk : Bool
  secretOk : Bool
  figOk : Bool
  figNew : Bool
  secretNew : Bool
  r0 : Remote
  sv0 : Saved
  tracked0 : Bool
  pre : List Effect
  body0 : String
  ct0 : Nat
  pendingCreate : Bool
  catEdited : Bool
  unchanged : Bool
  reget : Bool
  sent : String

def mkCtx (s : State) (v : View) (p : Plan) : Ctx :=
  let creating := !s.doc.hasId
  let secretOk := secretApproved s v
  let figOk := refsFig s.doc.body
  let figNew := figOk && (creating || !s.remote.fig)
  let secretNew := secretOk && (creating || !s.remote.secret)
  let body0 := if creating then "" else v.body
  let ct0 := if creating then (if p.target == 1 && s.createHtml then 1 else 2) else v.ct
  let pendingCreate := v.saved.pendingCreate || (creating && p.target != 1)
  let catEdited := s.doc.metaRev != 0 && v.saved.metaRev != s.doc.metaRev
  let unchanged :=
    v.saved.hasBase && !pendingCreate && v.saved.pendingPublish.isNone && !p.needsPending
      && !p.adopting && savedBaseCT v.saved.contentType == p.target && s.doc.body == v.saved.localBase
      && body0 == v.saved.remoteBase && !figNew && !secretNew
      && (p.target != 1 || (figOk == v.saved.attFig && secretOk == v.saved.attSecret))
      && linksOf s.doc.body secretOk == v.saved.docLinks
      && ct0 == p.target && (!catEdited || v.metaRev == s.doc.metaRev)
  { creating, lnk := linked v, secretOk, figOk, figNew, secretNew,
    r0 := if creating then
        { present := true, body := "", locked := false, isHtml := s.createHtml, owner := s.user, metaRev := 0,
          fig := false, secret := false }
      else s.remote,
    sv0 := if creating then (if p.target == 1 then Saved.empty else markCreated) else s.saved,
    tracked0 := s.pathTracked || creating,
    pre := if creating then (if p.target == 1 then [.createEntity, .getEntity] else [.createEntity])
      else [.getEntity],
    body0, ct0, pendingCreate, catEdited, unchanged,
    reget := !unchanged && (p.html || (s.doc.hasId && (figOk || secretOk))),
    sent := if p.target == 1 then htmlNorm s.doc.body secretOk else norm s.doc.body secretOk }

def Ctx.ups (k : Ctx) : List Effect := uploadEffects k.figNew k.secretNew

def Ctx.regetEffs (k : Ctx) : List Effect := if k.reget then [Effect.getEntity] else []

/-- The remote seen by the pre-PATCH re-GET, after the uploads (a concurrent Web UI edit, also on
an Entity this push just created, lands only if that re-GET happens). -/
def latestOf (k : Ctx) (fault : Fault) : Remote :=
  let r1 : Remote := { k.r0 with fig := k.r0.fig || k.figNew, secret := k.r0.secret || k.secretNew }
  match fault with
  | .concurrentEdit b h l o =>
    if k.reget then { r1 with body := b, isHtml := h, locked := l, owner := o, fig := r1.fig || embedsFig b }
    else r1
  | _ => r1

/-- After creation and uploads, before the PATCH. -/
def midOut (s : State) (k : Ctx) (fault : Fault) : PushOut :=
  { hasId := true, pathTracked := k.tracked0, saved := k.sv0, remote := latestOf k fault,
    remoteSidecar := s.remoteSidecar, baseSidecar := s.baseSidecar, uploadedSecret := k.secretNew,
    outcome := .interrupted, effects := k.pre ++ k.ups ++ k.regetEffs }

/-- The checks on the pre-PATCH re-GET. -/
def regetStop (s : State) (v : View) (p : Plan) (force : Bool) (confirm : Option String) (k : Ctx)
    (fault : Fault) : Option PushOut :=
  let latest := latestOf k fault
  let mid := midOut s k fault
  let ppMine := match v.saved.pendingPublish with
    | some pp => pp.user == s.user
    | none => false
  if !k.reget then none
  else if latest.locked then some { mid with outcome := .refusedLocked }
  else if p.html then
    if p.adopting && latest.owner != s.user then some { mid with outcome := .refusedHtml }
    else if (if latest.isHtml then 1 else 2) != k.ct0 then some { mid with outcome := .refusedModeMismatch }
    else if latest.body != k.body0 || (confirm.isSome && confirm != some latest.body) then
      if isRegHtml v.saved || ppMine || p.adopting then some { mid with outcome := .conflictHtml }
      else if latest.isHtml && latest.body != "" then some { mid with outcome := .refusedHtml }
      else some { mid with outcome := .conflictHtml }
    else none
  else if latest.isHtml && latest.body != "" then some { mid with outcome := .refusedHtml }
  else if v.saved.hasBase && !force
      && latest.body != (if resuming s v.saved then k.body0 else v.saved.remoteBase) then
    some (conflictOut s v.saved latest.body mid)
  else none

/-- Provisional state written just before the PATCH (`pending_publish`, `body_sent`). -/
def provisional (s : State) (v : View) (p : Plan) (k : Ctx) : Option Saved :=
  if p.html && !k.unchanged
      && (p.needsPending || v.saved.pendingPublish.isSome || (k.lnk && !v.saved.rememberedSecret)) then
    some { v.saved with
           pendingCreate := false, bodySent := false, rememberedSecret := k.lnk,
           pendingPublish :=
             if p.needsPending && v.saved.pendingPublish.isNone then
               some { targetCT := p.target, user := s.user, preBody := k.body0, preCT := k.ct0 }
             else v.saved.pendingPublish }
  else if k.pendingCreate && !p.html then
    some { markCreated with bodySent := true, pendingRemote := v.saved.pendingRemote, rememberedSecret := k.lnk }
  else none

/-- The base recorded after a successful push. -/
def finalSaved (s : State) (p : Plan) (k : Ctx) (body : String) : Saved :=
  { Saved.empty with
    hasBase := true, localBase := s.doc.body, remoteBase := body, contentType := p.target,
    metaRev := s.doc.metaRev, rememberedSecret := k.lnk,
    attFig := p.target == 1 && k.figOk, attSecret := p.target == 1 && k.secretOk,
    docLinks := linksOf s.doc.body k.secretOk }

/-- PATCH (unless nothing changed) and record the result. -/
def finishPush (s : State) (v : View) (p : Plan) (k : Ctx) (fault : Fault) : PushOut :=
  let latest := latestOf k fault
  let mid := midOut s k fault
  let prov := provisional s v p k
  let patched : Remote :=
    { latest with body := k.sent, isHtml := p.target == 1,
                  metaRev := if k.catEdited then s.doc.metaRev else latest.metaRev }
  let effs := k.pre ++ k.ups ++ k.regetEffs ++ (if k.unchanged then [] else [Effect.patchEntity p.target k.sent])
  let interrupted : Remote → PushOut := fun r =>
    { mid with saved := prov.getD k.sv0, pathTracked := k.tracked0 || prov.isSome, remote := r, effects := effs }
  let done : Remote → PushOut := fun r =>
    { mid with pathTracked := true, remote := r, outcome := .pushed, effects := effs,
               saved := finalSaved s p k r.body }
  if k.unchanged then done latest
  else
    match fault with
    | .patchFails => interrupted latest
    | .responseLost => interrupted patched
    | .lockAfterPatch => done { patched with locked := true }
    | _ => done patched

/-- Create (when the Document has no `id`), upload, re-GET, record provisional state, PATCH, and
record the new base. -/
def proceed (s : State) (v : View) (p : Plan) (force : Bool) (confirm : Option String)
    (fault : Fault) : PushOut :=
  let k := mkCtx s v p
  match fault, k.ups with
  | .uploadFails, u :: _ =>
    { hasId := true, pathTracked := k.tracked0, saved := k.sv0, remote := k.r0,
      remoteSidecar := s.remoteSidecar, baseSidecar := s.baseSidecar, uploadedSecret := false,
      outcome := .interrupted, effects := k.pre ++ [u] }
  | _, _ =>
    match regetStop s v p force confirm k fault with
    | some r => r
    | none => finishPush s v p k fault

def push (s : State) (force : Bool) (confirm : Option String) (fault : Fault) : PushOut :=
  match preflight s force confirm with
  | .stop r => r
  | .go v p => proceed s v p force confirm fault

def applyPush (s : State) (r : PushOut) : StepOut :=
  { state := { s with
               doc := { s.doc with hasId := r.hasId,
                                   order := if !s.doc.hasId && r.hasId then createdOrder s.doc.order
                                     else s.doc.order },
               pathTracked := r.pathTracked, saved := r.saved,
               remote := r.remote, remoteSidecar := r.remoteSidecar, baseSidecar := r.baseSidecar,
               secretUploaded := s.secretUploaded || r.uploadedSecret },
    outcome := r.outcome, effects := r.effects }

/-! ## Pull and merge -/

/-- `mergeMeta` for the category: `(local, base)` after a three-way merge with the remote. -/
def mergeCat (loc base rem : Nat) : Nat × Nat :=
  if rem == 0 then (loc, base) else (if loc == base then rem else loc, rem)

/-- The local Document after `mergeMeta` sets category `m` (only ever set, never deleted). -/
def withCat (d : Doc) (m : Nat) : Doc :=
  { d with metaRev := m, order := if m != 0 then setKey "category" d.order else d.order }

def pull (s : State) : StepOut :=
  if !s.doc.hasId then ⟨s, .refusedNoId, []⟩
  else
    let v := view s
    let sv := s.saved
    let g := [Effect.getEntity]
    let mc := mergeCat s.doc.metaRev sv.metaRev v.metaRev
    let withMeta : State := { s with doc := withCat s.doc mc.1, saved := { sv with metaRev := mc.2 } }
    if sv.pendingPublish.isSome then ⟨s, .refusedPendingPublish, g⟩
    else if isRegHtml sv then
      if v.ct != 1 then ⟨s, .refusedModeMismatch, g⟩
      else ⟨withMeta, .pulledMeta, g⟩
    else if v.ct == 1 && v.body != "" then ⟨s, .refusedHtml, g⟩
    else
      let upToDate := sv.hasBase && v.body == sv.remoteBase
      let dirty := sv.hasBase && s.doc.body != sv.localBase
      if dirty && upToDate then ⟨withMeta, .upToDate, g⟩
      else if dirty then
        match raiseConflict s sv v.body with
        | some (sv', rs, bs) => ⟨{ s with saved := sv', remoteSidecar := some rs, baseSidecar := some bs }, .conflict, g⟩
        | none => ⟨s, .refusedSidecar, g⟩
      else
        let src := reverse v.body
        if !sv.hasBase && s.doc.body != "" && s.doc.body != src then
          let sc : Sidecar := { body := src, «meta» := none }
          if sidecarOk s.remoteSidecar sc then ⟨{ s with remoteSidecar := some sc }, .noBaseConflict, g⟩
          else ⟨s, .refusedSidecar, g⟩
        else
          ⟨{ s with
             doc := { withCat s.doc mc.1 with body := src }, pathTracked := true,
             saved := { Saved.empty with
                        hasBase := true, localBase := src, remoteBase := v.body, contentType := 2,
                        metaRev := mc.2,
                        docLinks := sv.docLinks,
                        rememberedSecret := sv.rememberedSecret || bare sv.remoteBase 2 || pendBare sv } },
           if upToDate then .upToDate else .pulled, g⟩

def merge (s : State) : StepOut :=
  let sv := s.saved
  if s.doc.hasId && (isRegHtml sv || sv.pendingPublish.isSome) then ⟨s, .refusedHtmlMerge, []⟩
  else
    match s.remoteSidecar, s.baseSidecar with
    | some rs, some _ =>
      let sv' : Saved :=
        match s.doc.hasId, sv.pendingRemote with
        | true, some p =>
          { sv with hasBase := true, remoteBase := p, localBase := rs.body, contentType := 2,
                    pendingRemote := none, pendingCreate := false, bodySent := false,
                    rememberedSecret := sv.rememberedSecret || bare sv.remoteBase 2 }
        | _, _ => sv
      ⟨{ s with saved := sv', remoteSidecar := none, baseSidecar := none }, .resolved, []⟩
    | _, _ => ⟨s, .refusedNoConflict, []⟩

/-! ## The transition function -/

def ok (s : State) : StepOut := ⟨s, .ok, []⟩
def skip (s : State) : StepOut := ⟨s, .skipped, []⟩

def webUpdate (s : State) (r : Remote) : StepOut :=
  if s.remote.present then ok { s with remote := r } else skip s

def step (s : State) : Event → StepOut
  | .localEdit b => ok { s with doc := { s.doc with body := b } }
  | .setFormat f =>
    ok { s with doc := { s.doc with format := f,
                                    order := if f == .omitted then delKey "format" s.doc.order
                                      else setKey "format" s.doc.order } }
  | .setListed l =>
    ok { s with doc := { s.doc with listed := l,
                                    order := if l then setKey "attachments" s.doc.order
                                      else delKey "attachments" s.doc.order } }
  | .stripLegacyContentType =>
    if s.saved.hasBase && s.saved.contentType == 2 then ok { s with saved := { s.saved with contentType := 0 } }
    else skip s
  | .switchMachine u =>
    ok { s with user := u, pathTracked := false, saved := Saved.empty, remoteSidecar := none, baseSidecar := none }
  | .switchUser u => ok { s with user := u }
  | .webEdit b =>
    if s.remote.locked then skip s else webUpdate s { s.remote with body := b, fig := s.remote.fig || embedsFig b }
  | .webEditMeta => if s.remote.metaRev < 2 then webUpdate s { s.remote with metaRev := s.remote.metaRev + 1 } else skip s
  | .webSetLock l => webUpdate s { s.remote with locked := l }
  | .webSetHtml h => webUpdate s { s.remote with isHtml := h }
  | .webSetOwner u => webUpdate s { s.remote with owner := u }
  | .setCreateHtml h => ok { s with createHtml := h }
  | .push force confirm fault => applyPush s (push s force confirm fault)
  | .pull => pull s
  | .mergeResolved => merge s
  | .stripId =>
    if s.doc.hasId then ok { s with doc := { s.doc with hasId := false, order := delKey "id" s.doc.order } }
    else skip s
  | .restoreId =>
    if !s.doc.hasId && s.remote.present then
      ok { s with doc := { s.doc with hasId := true, order := setKey "id" s.doc.order } }
    else skip s

/-- Run events from a state, keeping every intermediate `StepOut` (what the oracle prints). -/
def runSteps : State → List Event → List StepOut
  | _, [] => []
  | s, ev :: evs => let o := step s ev; o :: runSteps o.state evs

def runTrace (s : State) (evs : List Event) : State :=
  evs.foldl (fun st ev => (step st ev).state) s

end Elport
