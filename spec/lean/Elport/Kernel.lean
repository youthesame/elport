import Lean.Data.Json

/-!
# elport sync kernel

`step : State → Event → StepOut` is the pure functional twin of one Document under
`sync.Push`, `sync.Pull`, and `sync.Merge` (`internal/sync/`), with the eLabFTW server, the Web UI,
the local state directory, and the sidecar files folded into one `State`.

Both HTML (`content_type = 1`, default for new Entities) and Markdown (`content_type = 2`) sync
bidirectionally through a single unified flow. Existing Entities with omitted `format:` follow the
server mode (stopping on mode mismatch with the saved base). Explicit `format:` switches on a
non-empty Entity require confirmation (`assumeYes` / `--yes`).
-/

namespace Elport
open Lean

inductive Format where
  | omitted
  | markdown
  | html
deriving Repr, DecidableEq, ToJson, FromJson

structure Doc where
  body : String
  format : Format
  hasId : Bool
  listed : Bool
  metaRev : Nat
  order : List String
deriving Repr, DecidableEq, ToJson, FromJson

structure Saved where
  hasBase : Bool
  localBase : String
  remoteBase : String
  contentType : Nat
  metaRev : Nat
  pendingCreate : Bool
  bodySent : Bool
  pendingBody : Option String
  pendingBodyCT : Nat
  pendingRemote : Option String
  pendingRemoteCT : Nat
  rememberedSecret : Bool
  attFig : Bool
  attSecret : Bool
  docLinks : String
deriving Repr, DecidableEq, ToJson, FromJson

structure Remote where
  present : Bool
  body : String
  locked : Bool
  isHtml : Bool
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

structure Sidecar where
  body : String
  «meta» : Option SidecarMeta
deriving Repr, DecidableEq, ToJson, FromJson

structure State where
  doc : Doc
  pathTracked : Bool
  saved : Saved
  remote : Remote
  remoteSidecar : Option Sidecar
  baseSidecar : Option Sidecar
  secretUploaded : Bool
deriving Repr, DecidableEq, ToJson, FromJson

inductive Fault where
  | none
  | uploadFails
  | patchFails
  | responseLost
  | concurrentEdit (body : String) (isHtml : Bool) (locked : Bool)
  | lockAfterPatch
deriving Repr, DecidableEq, ToJson, FromJson

inductive Event where
  | localEdit (body : String)
  | setFormat (format : Format)
  | setListed (listed : Bool)
  | stripLegacyContentType
  | switchMachine
  | webEdit (body : String)
  | webEditMeta
  | webSetLock (locked : Bool)
  | webSetHtml (html : Bool)
  | push (force : Bool) (assumeYes : Bool) (fault : Fault)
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
  | refusedLocked
  | refusedModeMismatch
  | refusedConfirmSwitch
  | refusedNoBase
  | refusedSidecar
  | refusedTrackedPath
  | refusedEmptyBody
  | pulled
  | upToDate
  | noBaseConflict
  | refusedNoId
  | resolved
  | refusedNoConflict
deriving Repr, DecidableEq, ToJson, FromJson

inductive Effect where
  | getEntity
  | createEntity (contentType : Nat)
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
    pendingCreate := false, bodySent := false, pendingBody := none, pendingBodyCT := 0,
    pendingRemote := none, pendingRemoteCT := 0,
    rememberedSecret := false, attFig := false, attSecret := false, docLinks := "" }

def State.init : State :=
  { doc := { body := "v1", format := .omitted, hasId := false, listed := false, metaRev := 0,
             order := ["title"] },
    pathTracked := false, saved := Saved.empty,
    remote := { present := false, body := "", locked := false, isHtml := false,
                metaRev := 0, fig := false, secret := false },
    remoteSidecar := none, baseSidecar := none, secretUploaded := false }

/-! ## Body symbols -/

def rawHtml (b : String) (url : Bool) : String :=
  match b with
  | "v1|html" => "v1|html_raw"
  | "v1|html_comment" => "v1|html_comment_raw"
  | "v2|html" => "v2|html_raw"
  | "v3|html" => "v3|html_raw"
  | "link_secret|html" => if url then "link_secret|html_raw_url" else "link_secret|html_raw"
  | b => b

def norm (b : String) (url : Bool) : String :=
  match b with
  | "v1" => "v1|norm"
  | "v1|comment" => "v1|comment_norm"
  | "v2" => "v2|norm"
  | "v3" => "v3|norm"
  | "web_1" => "web_1"
  | "web_2" => "web_2"
  | "link_secret" => if url then "link_secret|norm_url" else "link_secret|norm"
  | "link_secret|sec_url" => "link_secret|norm_url"
  | "link_secret|html_sec_url" => "link_secret|html_url"
  | b => rawHtml b url

def htmlNorm (b : String) (url : Bool) : String :=
  match b with
  | "" => ""
  | "v1" => "v1|html"
  | "v1|comment" => "v1|html_comment"
  | "v2" => "v2|html"
  | "v3" => "v3|html"
  | "web_1" => "web_html_1"
  | "web_2" => "web_html_2"
  | "bt_secret_md" => "bt_html_secret"
  | "link_secret" => if url then "link_secret|html_url" else "link_secret|html"
  | "link_secret|sec_url" => "link_secret|html_url"
  | "link_secret|html_sec_url" => "link_secret|html_url"
  | b => rawHtml b url

def canonHtml (b : String) : String :=
  match b with
  | "v1|html_raw" | "v1|html_comment" | "v1|html_comment_raw" => "v1|html"
  | "v2|html_raw" => "v2|html"
  | "v3|html_raw" => "v3|html"
  | "link_secret|html_raw" => "link_secret|html"
  | "link_secret|html_raw_url" => "link_secret|html_url"
  | b => b

def equivHtml (a b : String) : Bool :=
  canonHtml a == canonHtml b

def remoteMatchesBase (remoteBody savedRemoteBase : String) (curCT savedCT : Nat) : Bool :=
  if curCT != savedCT then false
  else if curCT == 1 then equivHtml remoteBody savedRemoteBase
  else remoteBody == savedRemoteBase

def reverseMD (b : String) : String :=
  match b with
  | "v1|norm" => "v1"
  | "v1|comment_norm" => "v1|comment"
  | "v2|norm" => "v2"
  | "v3|norm" => "v3"
  | "link_secret|norm" | "link_secret|norm_url" => "link_secret"
  | "v1|html_raw" => "v1|html"
  | "v1|html_comment_raw" => "v1|html_comment"
  | "v2|html_raw" => "v2|html"
  | "v3|html_raw" => "v3|html"
  | "link_secret|html_url" | "link_secret|html_raw" | "link_secret|html_raw_url" => "link_secret|html"
  | b => b

def reverseHTML (b : String) : String :=
  match b with
  | "" => ""
  | "v1|html" | "v1|html_raw" | "v1|html_comment" | "v1|html_comment_raw" => "v1"
  | "v1|comment_norm" => "v1|norm"
  | "v2|html" | "v2|html_raw" => "v2"
  | "v3|html" | "v3|html_raw" => "v3"
  | "web_html_1" => "web_1"
  | "web_html_2" => "web_2"
  | "bt_html_secret" => "bt_secret_md"
  | "link_secret|html" | "link_secret|html_url" | "link_secret|html_raw" | "link_secret|html_raw_url" => "link_secret"
  | b => b

def reverseFor (b : String) (ct : Nat) : String :=
  if ct == 1 then reverseHTML b else reverseMD b

def reverseForReserved (b : String) (ct : Nat) (secReserved : Bool) : String :=
  if secReserved then
    if ct == 1 && (b == "link_secret|html_url" || b == "link_secret|html_raw_url") then
      "link_secret|sec_url"
    else if ct != 1 && b == "link_secret|norm_url" then
      "link_secret|sec_url"
    else if ct != 1 && (b == "link_secret|html_url" || b == "link_secret|html_raw_url") then
      "link_secret|html_sec_url"
    else
      reverseFor b ct
  else
    reverseFor b ct

def refreshPreservedLocal (localBase remBody : String) (secReserved : Bool) : String :=
  if secReserved && localBase == "link_secret" && (remBody == "link_secret|html_url" || remBody == "link_secret|html_raw_url") then
    "link_secret|sec_url"
  else
    localBase

def hasLocalLoss (localBase : String) (ct : Nat) : Bool :=
  ct == 1 && (localBase == "v1|comment" || localBase == "v1|html_comment")

def bare (b : String) (ct : Nat) : Bool :=
  (b == "link_secret|norm" && ct != 1)
    || b == "link_secret|html"
    || b == "link_secret|html_raw"
    || (b == "bt_html_secret" && ct == 1)

def embedsFigHtml (b : String) : Bool :=
  b == "v1|html" || b == "v2|html" || b == "v3|html"
    || b == "v1|html_raw" || b == "v1|html_comment" || b == "v1|html_comment_raw"
    || b == "v2|html_raw" || b == "v3|html_raw"
    || b == "link_secret|html" || b == "link_secret|html_url"
    || b == "link_secret|html_raw" || b == "link_secret|html_raw_url"
    || b == "link_secret|html_sec_url"

def embedsFig (b : String) : Bool :=
  b == "v1|norm" || b == "v1|comment_norm" || b == "v2|norm" || b == "v3|norm"
    || b == "link_secret|norm" || b == "link_secret|norm_url"
    || embedsFigHtml b

def embedsSecretHtml (b : String) : Bool :=
  b == "link_secret|html_url" || b == "link_secret|html_raw_url" || b == "link_secret|html_sec_url"

def embedsSecret (b : String) : Bool :=
  b == "link_secret|norm_url" || embedsSecretHtml b

def filterDocLinks (dl remBody : String) (ct : Nat) : String :=
  let hasFig := if ct == 1 then embedsFigHtml remBody else embedsFig remBody
  let hasSec := if ct == 1 then embedsSecretHtml remBody else embedsSecret remBody
  let parts := (dl.splitOn "+").filter fun p =>
    if p.startsWith "fig." then hasFig
    else if p.startsWith "secret." then hasSec
    else p != ""
  String.intercalate "+" parts

def refsSecret (b : String) : Bool :=
  b == "link_secret" || b == "link_secret|html"

def refsFig (b : String) : Bool :=
  b == "v1" || b == "v1|comment" || b == "v2" || b == "v3" || b == "link_secret" || b == "link_secret|sec_url"
    || b == "v1|html" || b == "v1|html_comment" || b == "v2|html" || b == "v3|html" || b == "link_secret|html" || b == "link_secret|html_sec_url"

def htmlRefs (b : String) : Bool :=
  b == "v1|html" || b == "v1|html_comment" || b == "v2|html" || b == "v3|html" || b == "link_secret|html" || b == "link_secret|html_sec_url"

def linksOf (b : String) (secretOk : Bool) : String :=
  let fam := if htmlRefs b then "html" else "markdown"
  let fig := if refsFig b then ["fig." ++ fam] else []
  let sec := if refsSecret b && secretOk then ["secret." ++ fam] else []
  String.intercalate "+" (fig ++ sec)

def savedBaseCT (ct : Nat) : Nat :=
  if ct == 1 || ct == 2 then ct else 2

def pendingRemCT (sv : Saved) : Nat :=
  if sv.pendingRemoteCT == 1 || sv.pendingRemoteCT == 2 then sv.pendingRemoteCT else 2

def pendingBodyCTOf (sv : Saved) : Nat :=
  if sv.pendingBodyCT == 1 || sv.pendingBodyCT == 2 then sv.pendingBodyCT else savedBaseCT sv.contentType

def pendBare (sv : Saved) : Bool :=
  match sv.pendingRemote with
  | some p => bare p (pendingRemCT sv)
  | none => false

def setKey (k : String) (ord : List String) : List String :=
  if ord.contains k then ord else ord ++ [k]

def delKey (k : String) (ord : List String) : List String :=
  ord.filter (· != k)

def createdOrder (ord : List String) : List String :=
  setKey "profile" (setKey "entity" (setKey "id" ord))

structure View where
  hasRemote : Bool
  body : String
  ct : Nat
  locked : Bool
  metaRev : Nat
  saved : Saved
deriving Repr, DecidableEq

def view (s : State) : View :=
  if s.doc.hasId then
    if s.remote.present then
      { hasRemote := true, body := s.remote.body, ct := if s.remote.isHtml then 1 else 2,
        locked := s.remote.locked, metaRev := s.remote.metaRev, saved := s.saved }
    else
      { hasRemote := true, body := "", ct := 2, locked := false, metaRev := 0, saved := s.saved }
  else
    { hasRemote := false, body := "", ct := 0, locked := false, metaRev := 0, saved := Saved.empty }

def linked (v : View) : Bool :=
  v.saved.rememberedSecret
    || bare v.body v.ct
    || bare v.saved.remoteBase (savedBaseCT v.saved.contentType)
    || pendBare v.saved

def isSecretRemoteLinked (s : State) : Bool :=
  linked (view s)

def secretApproved (s : State) (v : View) : Bool :=
  s.doc.listed || (refsSecret s.doc.body && !linked v)

def canResumePendingCreate (v : View) (sv : Saved) : Bool :=
  match sv.pendingBody with
  | some pb =>
    sv.hasBase && sv.pendingCreate && sv.bodySent && sv.pendingRemote.isNone &&
      remoteMatchesBase v.body pb v.ct (pendingBodyCTOf sv)
  | none => false

inductive FormatRes where
  | ok (ct : Nat)
  | mismatch
deriving Repr, DecidableEq

def resolveEffectiveCT (fmt : Format) (hasRemote : Bool) (remoteCT : Nat) (sv : Saved) : FormatRes :=
  match fmt with
  | .html => .ok 1
  | .markdown => .ok 2
  | .omitted =>
    if !hasRemote then .ok 1
    else if sv.hasBase && savedBaseCT sv.contentType != remoteCT then
      .mismatch
    else if remoteCT == 1 then .ok 1
    else .ok 2

def canAdopt (s : State) (v : View) (target : Nat) : Bool :=
  if !v.hasRemote || v.saved.hasBase || v.ct != target || s.doc.body == "" then false
  else
    let refSecApproved := refsSecret s.doc.body && secretApproved s v
    let uploadsMatch := (!refsFig s.doc.body || s.remote.fig) && (!refSecApproved || s.remote.secret)
    let rendered := if target == 1 then htmlNorm s.doc.body refSecApproved else norm s.doc.body refSecApproved
    let bodyMatches := if target == 1 then equivHtml rendered v.body else rendered == v.body
    uploadsMatch && bodyMatches

def canAdoptPush (s : State) (v : View) (target : Nat) : Bool :=
  canAdopt s v target && (s.doc.metaRev == 0 || v.metaRev == s.doc.metaRev)

/-! ## Push -/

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

def sidecarOk (cur : Option Sidecar) (new : Sidecar) : Bool :=
  match cur with
  | none => true
  | some c => c == new

def isLossyPreserveConflict (sv : Saved) (body : String) (ct : Nat) : Bool :=
  sv.hasBase && savedBaseCT sv.contentType == 1 && ct == 1 &&
    !remoteMatchesBase body sv.remoteBase ct 1 &&
    hasLocalLoss sv.localBase ct

def conflictRemoteBody (sv : Saved) (body : String) (ct : Nat) (secReserved : Bool) : String :=
  if sv.hasBase && savedBaseCT sv.contentType == 1 && ct == 1 && remoteMatchesBase body sv.remoteBase ct 1 then
    refreshPreservedLocal sv.localBase body secReserved
  else
    reverseForReserved body ct secReserved

def conflictBaseBody (sv : Saved) (body : String) (ct : Nat) (secReserved : Bool) : String :=
  if isLossyPreserveConflict sv body ct then reverseForReserved sv.remoteBase (savedBaseCT sv.contentType) secReserved
  else sv.localBase

def raiseConflict (s : State) (sv : Saved) (body : String) (ct : Nat) : Option (Saved × Sidecar × Sidecar) :=
  let remLinked := sv.rememberedSecret || bare body ct || bare sv.remoteBase (savedBaseCT sv.contentType) || pendBare sv
  let secReserved := remLinked && !s.doc.listed
  let rs : Sidecar := { body := conflictRemoteBody sv body ct secReserved, «meta» := some (docMeta s) }
  let bs : Sidecar := { body := conflictBaseBody sv body ct secReserved, «meta» := some (docMeta s) }
  if sidecarOk s.remoteSidecar rs && sidecarOk s.baseSidecar bs then
    some ({ sv with
            pendingCreate := false,
            bodySent := false,
            pendingBody := none,
            pendingBodyCT := 0,
            pendingRemote := some body,
            pendingRemoteCT := ct,
            rememberedSecret := sv.rememberedSecret || bare body ct || pendBare sv },
      rs, bs)
  else none

def conflictOut (s : State) (sv : Saved) (body : String) (ct : Nat) (base : PushOut) : PushOut :=
  match raiseConflict s sv body ct with
  | some (sv', rs, bs) =>
    { base with saved := sv', remoteSidecar := some rs, baseSidecar := some bs, outcome := .conflict }
  | none => { base with outcome := .refusedSidecar }

inductive Pre where
  | stop (r : PushOut)
  | go (v : View) (target : Nat) (adopted : Bool)

def preflight (s : State) (force assumeYes : Bool) : Pre :=
  if !force && s.doc.body == "" then .stop (refuse s .refusedEmptyBody [])
  else if !s.doc.hasId && s.pathTracked then .stop (refuse s .refusedTrackedPath [])
  else
    let v := view s
    let g := if s.doc.hasId then [Effect.getEntity] else []
    if v.locked then .stop (refuse s .refusedLocked g)
    else
      match resolveEffectiveCT s.doc.format s.doc.hasId v.ct v.saved with
      | .mismatch => .stop (refuse s .refusedModeMismatch g)
      | .ok target =>
        let adopted := canAdoptPush s v target
        let modeSwitching := s.doc.hasId && s.doc.format != .omitted && target != v.ct && v.body != ""
        let remoteUnchanged := v.saved.hasBase && remoteMatchesBase v.body v.saved.remoteBase v.ct (savedBaseCT v.saved.contentType)
        if s.doc.hasId && !v.saved.hasBase && !adopted && !force then
          .stop (refuse s .refusedNoBase g)
        else if v.hasRemote && v.saved.hasBase && !canResumePendingCreate v v.saved && !remoteUnchanged && !force then
          .stop (conflictOut s v.saved v.body v.ct (refuse s .conflict g))
        else if modeSwitching && !assumeYes then
          .stop (refuse s .refusedConfirmSwitch g)
        else .go v target adopted

def uploadEffects (fig secret : Bool) : List Effect :=
  (if fig then [Effect.uploadRegular] else []) ++ (if secret then [Effect.uploadSecret] else [])

def markCreated (ct : Nat) : Saved :=
  { Saved.empty with hasBase := true, contentType := ct, pendingCreate := true }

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
  modeSwitching : Bool
  unchanged : Bool
  reget : Bool
  sent : String

def mkCtx (s : State) (v : View) (target : Nat) (adopted : Bool) : Ctx :=
  let creating := !s.doc.hasId
  let secretOk := secretApproved s v
  let figOk := refsFig s.doc.body
  let figNew := figOk && (creating || !s.remote.fig)
  let secretNew := secretOk && (creating || !s.remote.secret)
  let body0 := if creating then "" else v.body
  let ct0 := if creating then target else v.ct
  let pendingCreate := v.saved.pendingCreate || creating
  let catEdited := s.doc.metaRev != 0 && v.saved.metaRev != s.doc.metaRev
  let modeSwitching := s.doc.hasId && s.doc.format != .omitted && target != v.ct && v.body != ""
  let payloadMatches := ct0 == target && (!catEdited || v.metaRev == s.doc.metaRev)
  let remoteUnchanged := v.saved.hasBase && remoteMatchesBase body0 v.saved.remoteBase ct0 (savedBaseCT v.saved.contentType)
  let unchanged :=
    (adopted && !figNew && !secretNew && payloadMatches) ||
    (v.saved.hasBase && !pendingCreate && savedBaseCT v.saved.contentType == target && ct0 == target
      && s.doc.body == v.saved.localBase && remoteUnchanged
      && !figNew && !secretNew
      && (target != 1 || (figOk == v.saved.attFig && secretOk == v.saved.attSecret))
      && linksOf s.doc.body secretOk == v.saved.docLinks
      && payloadMatches)
  { creating, lnk := linked v, secretOk, figOk, figNew, secretNew,
    r0 := if creating then
        { present := true, body := "", locked := false, isHtml := target == 1, metaRev := 0,
          fig := false, secret := false }
      else s.remote,
    sv0 := if creating then markCreated target else s.saved,
    tracked0 := s.pathTracked || creating,
    pre := if creating then [.createEntity target] else [.getEntity],
    body0, ct0, pendingCreate, catEdited, modeSwitching, unchanged,
    reget := !unchanged,
    sent := if target == 1 then htmlNorm s.doc.body secretOk else norm s.doc.body secretOk }

def Ctx.ups (k : Ctx) : List Effect := uploadEffects k.figNew k.secretNew

def Ctx.regetEffs (k : Ctx) : List Effect := if k.reget then [Effect.getEntity] else []

def latestOf (k : Ctx) (fault : Fault) : Remote :=
  let r1 : Remote := { k.r0 with fig := k.r0.fig || k.figNew, secret := k.r0.secret || k.secretNew }
  match fault with
  | .concurrentEdit b h l =>
    if k.reget then { r1 with body := b, isHtml := h, locked := l, fig := r1.fig || embedsFig b }
    else r1
  | _ => r1

def midOut (s : State) (k : Ctx) (fault : Fault) : PushOut :=
  { hasId := true, pathTracked := k.tracked0, saved := k.sv0, remote := latestOf k fault,
    remoteSidecar := s.remoteSidecar, baseSidecar := s.baseSidecar, uploadedSecret := k.secretNew,
    outcome := .interrupted, effects := k.pre ++ k.ups ++ k.regetEffs }

def regetStop (s : State) (v : View) (k : Ctx) (fault : Fault) : Option PushOut :=
  let latest := latestOf k fault
  let latestCT := if latest.isHtml then 1 else 2
  let mid := midOut s k fault
  if !k.reget then none
  else if latest.locked then some { mid with outcome := .refusedLocked }
  else if latestCT != k.ct0 then some { mid with outcome := .refusedModeMismatch }
  else if latest.body != k.body0 then
    if v.saved.hasBase then some (conflictOut s v.saved latest.body latestCT mid)
    else some { mid with outcome := .conflict }
  else none

def provisional (v : View) (target : Nat) (k : Ctx) : Option Saved :=
  if k.pendingCreate && !k.unchanged then
    some { markCreated target with
           bodySent := true,
           pendingBody := some k.sent,
           pendingBodyCT := target,
           pendingRemote := v.saved.pendingRemote,
           pendingRemoteCT := if v.saved.pendingRemote.isSome then pendingRemCT v.saved else 0,
           rememberedSecret := k.lnk }
  else none

def finalSaved (s : State) (target : Nat) (k : Ctx) (body : String) : Saved :=
  { Saved.empty with
    hasBase := true, localBase := s.doc.body, remoteBase := body, contentType := target,
    metaRev := s.doc.metaRev, rememberedSecret := k.lnk,
    attFig := target == 1 && k.figOk, attSecret := target == 1 && k.secretOk,
    docLinks := linksOf s.doc.body k.secretOk }

def finishPush (s : State) (v : View) (target : Nat) (k : Ctx) (fault : Fault) : PushOut :=
  let latest := latestOf k fault
  let mid := midOut s k fault
  let prov := provisional v target k
  let patched : Remote :=
    { latest with body := k.sent, isHtml := target == 1,
                  metaRev := if k.catEdited then s.doc.metaRev else latest.metaRev }
  let effs := k.pre ++ k.ups ++ k.regetEffs ++ (if k.unchanged then [] else [Effect.patchEntity target k.sent])
  let interrupted : Remote → PushOut := fun r =>
    { mid with saved := prov.getD k.sv0, pathTracked := k.tracked0 || prov.isSome, remote := r, effects := effs }
  let done : Remote → PushOut := fun r =>
    { mid with pathTracked := true, remote := r, outcome := .pushed, effects := effs,
               saved := finalSaved s target k r.body }
  if k.unchanged then done latest
  else
    match fault with
    | .patchFails => interrupted latest
    | .responseLost => interrupted patched
    | .lockAfterPatch => done { patched with locked := true }
    | _ => done patched

def proceed (s : State) (v : View) (target : Nat) (adopted : Bool) (fault : Fault) : PushOut :=
  let k := mkCtx s v target adopted
  match fault, k.ups with
  | .uploadFails, u :: _ =>
    { hasId := true, pathTracked := k.tracked0, saved := k.sv0, remote := k.r0,
      remoteSidecar := s.remoteSidecar, baseSidecar := s.baseSidecar, uploadedSecret := false,
      outcome := .interrupted, effects := k.pre ++ [u] }
  | _, _ =>
    match regetStop s v k fault with
    | some r => r
    | none => finishPush s v target k fault

def push (s : State) (force assumeYes : Bool) (fault : Fault) : PushOut :=
  match preflight s force assumeYes with
  | .stop r => r
  | .go v target adopted => proceed s v target adopted fault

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

def mergeCat (loc base rem : Nat) : Nat × Nat :=
  if rem == 0 then (loc, base) else (if loc == base then rem else loc, rem)

def withCat (d : Doc) (m : Nat) : Doc :=
  { d with metaRev := m, order := if m != 0 then setKey "category" d.order else d.order }

def pull (s : State) : StepOut :=
  if !s.doc.hasId then ⟨s, .refusedNoId, []⟩
  else
    let v := view s
    let sv := s.saved
    let g := [Effect.getEntity]
    match resolveEffectiveCT s.doc.format true v.ct sv with
    | .mismatch => ⟨s, .refusedModeMismatch, g⟩
    | .ok target =>
      if sv.hasBase && savedBaseCT sv.contentType != v.ct then
        ⟨s, .refusedModeMismatch, g⟩
      else
        let mc := mergeCat s.doc.metaRev sv.metaRev v.metaRev
        let withMeta : State := { s with doc := withCat s.doc mc.1, saved := { sv with metaRev := mc.2 } }
        let upToDate := sv.hasBase && remoteMatchesBase v.body sv.remoteBase v.ct (savedBaseCT sv.contentType)
        let dirty := sv.hasBase && s.doc.body != sv.localBase
        if dirty && upToDate then ⟨withMeta, .upToDate, g⟩
        else if !sv.hasBase && s.doc.body != "" && canAdopt s v target then
          let refSecApproved := refsSecret s.doc.body && secretApproved s v
          let figOk := refsFig s.doc.body
          let secAtt := (s.doc.listed && s.remote.secret) || (refSecApproved && s.remote.secret)
          ⟨{ s with
             doc := withCat s.doc mc.1, pathTracked := true,
             saved := { Saved.empty with
                        hasBase := true, localBase := s.doc.body, remoteBase := v.body,
                        contentType := v.ct, metaRev := mc.2,
                        docLinks := linksOf s.doc.body refSecApproved,
                        attFig := v.ct == 1 && figOk && s.remote.fig,
                        attSecret := v.ct == 1 && secAtt,
                        rememberedSecret := sv.rememberedSecret || bare v.body v.ct } },
           .upToDate, g⟩
        else if dirty || isLossyPreserveConflict sv v.body v.ct then
          match raiseConflict s sv v.body v.ct with
          | some (sv', rs, bs) => ⟨{ s with saved := sv', remoteSidecar := some rs, baseSidecar := some bs }, .conflict, g⟩
          | none => ⟨s, .refusedSidecar, g⟩
        else
          let remLinked := sv.rememberedSecret || bare v.body v.ct
            || bare sv.remoteBase (savedBaseCT sv.contentType) || pendBare sv
          let secReserved := remLinked && !s.doc.listed
          let src :=
            if sv.hasBase && savedBaseCT sv.contentType == 1 && v.ct == 1 && upToDate then
              refreshPreservedLocal sv.localBase v.body secReserved
            else
              reverseForReserved v.body v.ct secReserved
          if !sv.hasBase && s.doc.body != "" && s.doc.body != src then
            let sc : Sidecar := { body := src, «meta» := none }
            if sidecarOk s.remoteSidecar sc then ⟨{ s with remoteSidecar := some sc }, .noBaseConflict, g⟩
            else ⟨s, .refusedSidecar, g⟩
          else
            ⟨{ s with
               doc := { withCat s.doc mc.1 with body := src }, pathTracked := true,
               saved := { Saved.empty with
                          hasBase := true, localBase := src, remoteBase := v.body, contentType := v.ct,
                          metaRev := mc.2,
                          docLinks := filterDocLinks sv.docLinks v.body v.ct,
                          attFig := v.ct == 1 && embedsFigHtml v.body && s.remote.fig,
                          attSecret := v.ct == 1 && embedsSecretHtml v.body && s.remote.secret,
                          rememberedSecret := sv.rememberedSecret || bare v.body v.ct
                            || bare sv.remoteBase (savedBaseCT sv.contentType) || pendBare sv } },
             if upToDate then .upToDate else .pulled, g⟩

def merge (s : State) : StepOut :=
  let sv := s.saved
  match s.remoteSidecar, s.baseSidecar with
  | some rs, some _ =>
    let sv' : Saved :=
      match s.doc.hasId, sv.pendingRemote with
      | true, some p =>
        let pct := pendingRemCT sv
        { sv with hasBase := true, remoteBase := p, localBase := rs.body, contentType := pct,
                  pendingRemote := none, pendingRemoteCT := 0,
                  pendingCreate := false, bodySent := false, pendingBody := none, pendingBodyCT := 0,
                  rememberedSecret := sv.rememberedSecret || bare sv.remoteBase (savedBaseCT sv.contentType)
                    || bare p pct }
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
  | .switchMachine =>
    ok { s with pathTracked := false, saved := Saved.empty, remoteSidecar := none, baseSidecar := none }
  | .webEdit b =>
    if s.remote.locked then skip s else webUpdate s { s.remote with body := b, fig := s.remote.fig || embedsFig b }
  | .webEditMeta => if s.remote.metaRev < 2 then webUpdate s { s.remote with metaRev := s.remote.metaRev + 1 } else skip s
  | .webSetLock l => webUpdate s { s.remote with locked := l }
  | .webSetHtml h => webUpdate s { s.remote with isHtml := h }
  | .push force assumeYes fault => applyPush s (push s force assumeYes fault)
  | .pull => pull s
  | .mergeResolved => merge s
  | .stripId =>
    if s.doc.hasId then ok { s with doc := { s.doc with hasId := false, order := delKey "id" s.doc.order } }
    else skip s
  | .restoreId =>
    if !s.doc.hasId && s.remote.present then
      ok { s with doc := { s.doc with hasId := true, order := setKey "id" s.doc.order } }
    else skip s

def runSteps : State → List Event → List StepOut
  | _, [] => []
  | s, ev :: evs => let o := step s ev; o :: runSteps o.state evs

def runTrace (s : State) (evs : List Event) : State :=
  evs.foldl (fun st ev => (step st ev).state) s

end Elport
