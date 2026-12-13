import Elport.Kernel

/-!
# Safety theorems for the sync kernel

Every theorem quantifies over all states and events of `Elport.Kernel` (all faults included); the Go
differential tests tie the kernel to `sync.Push`, `sync.Pull`, and `sync.Merge`.

Hypotheses mirror the Go check order where it matters: an empty body is refused before the
tracked-path check (#131), and the per-Entity theorems assume the Document has an `id` bound to an
existing Entity, which `inv_reachable` shows holds in every reachable state.
-/

namespace Elport

theorem step_push (s : State) (f : Bool) (c : Option String) (x : Fault) :
    step s (.push f c x) = applyPush s (push s f c x) := rfl

theorem applyPush_refuse (s : State) (o : Outcome) (g : List Effect) :
    applyPush s (refuse s o g) = ⟨s, o, g⟩ := by
  rcases s with ⟨⟨⟩, _, _, _, _, _, _, _⟩
  simp [applyPush, refuse]

theorem decideMode_ne_pushed (s : State) (v : View) (c : Option String) (o : Outcome)
    (h : decideMode s v c = .refuse o) : o ≠ .pushed := by
  unfold decideMode at h
  dsimp only at h
  repeat' split at h
  all_goals (try cases h) <;> simp_all

theorem decideMode_ne_interrupted (s : State) (v : View) (c : Option String) (o : Outcome)
    (h : decideMode s v c = .refuse o) : o ≠ .interrupted := by
  unfold decideMode at h
  dsimp only at h
  repeat' split at h
  all_goals (try cases h) <;> simp_all

theorem conflictOut_eq (s : State) (sv : Saved) (b : String) (base : PushOut) :
    ∃ sv' rsc bsc o, conflictOut s sv b base =
      { base with saved := sv', remoteSidecar := rsc, baseSidecar := bsc, outcome := o } ∧
      (o = .conflict ∨ o = .refusedSidecar) := by
  unfold conflictOut
  split
  · exact ⟨_, _, _, _, rfl, Or.inl rfl⟩
  · exact ⟨base.saved, base.remoteSidecar, base.baseSidecar, _, rfl, Or.inr rfl⟩

theorem preflight_stop (s : State) (f : Bool) (c : Option String) (r : PushOut)
    (h : preflight s f c = .stop r) :
    r.remote = s.remote ∧ (∀ e ∈ r.effects, e.isWrite = false) ∧ r.uploadedSecret = false ∧
      r.hasId = s.doc.hasId ∧ r.outcome ≠ .pushed ∧ r.outcome ≠ .interrupted := by
  unfold preflight at h
  dsimp only at h
  repeat' split at h
  all_goals (cases h)
  all_goals first
    | (simp [refuse, Effect.isWrite]; done)
    | (simp [refuse, Effect.isWrite]
       exact ⟨decideMode_ne_pushed _ _ _ _ (by assumption), decideMode_ne_interrupted _ _ _ _ (by assumption)⟩)
    | (obtain ⟨_, _, _, o, he, ho⟩ := conflictOut_eq s (view s).saved (view s).body (refuse s .conflict [.getEntity])
       rw [he]; rcases ho with rfl | rfl <;> simp [refuse, Effect.isWrite])
    | (obtain ⟨_, _, _, o, he, ho⟩ := conflictOut_eq s (view s).saved (view s).body (refuse s .conflict [])
       rw [he]; rcases ho with rfl | rfl <;> simp [refuse, Effect.isWrite])

theorem push_of_stop {s : State} {f : Bool} {c : Option String} {r : PushOut} (x : Fault)
    (h : preflight s f c = .stop r) : push s f c x = r := by
  simp [push, h]

theorem push_of_go {s : State} {f : Bool} {c : Option String} {v : View} {p : Plan} (x : Fault)
    (h : preflight s f c = .go v p) : push s f c x = proceed s v p f c x := by
  simp [push, h]

theorem preflight_go (s : State) (f : Bool) (c : Option String) (v : View) (p : Plan)
    (h : preflight s f c = .go v p) :
    v = view s ∧ (view s).locked = false ∧ decideMode s (view s) c = .go p ∧
      (s.doc.hasId = true ∨ s.pathTracked = false) ∧ (f = true ∨ s.doc.body ≠ "") := by
  unfold preflight at h
  dsimp only at h
  repeat' split at h
  all_goals (cases h)
  all_goals (refine ⟨rfl, ?_⟩; simp_all; constructor <;> (cases f <;> cases hh : s.doc.hasId <;> simp_all))

/-- Locked Entities are never written, even with `--force`, `--confirm-remote`, or any fault. -/
theorem no_write_to_locked (s : State) (f : Bool) (c : Option String) (x : Fault)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true) (hl : s.remote.locked = true) :
    (∀ e ∈ (step s (.push f c x)).effects, e.isWrite = false) ∧
      (step s (.push f c x)).state.remote = s.remote ∧
      (step s (.push f c x)).outcome ≠ .pushed := by
  have hpre : ∃ r, preflight s f c = .stop r := by
    unfold preflight
    simp only [view, hid, hp, hl, Bool.not_true, Bool.false_and, ite_true]
    split <;> simp
  obtain ⟨r, hr⟩ := hpre
  obtain ⟨h1, h2, -, -, h5, -⟩ := preflight_stop s f c r hr
  simp only [step_push, applyPush, push_of_stop x hr]
  exact ⟨h2, h1, h5⟩

/-- #131: a Document without `id` at a tracked path is refused before any API call. -/
theorem tracked_path_without_id_refused (s : State) (f : Bool) (c : Option String) (x : Fault)
    (ht : s.pathTracked = true) (hn : s.doc.hasId = false) :
    (step s (.push f c x)).effects = [] ∧ (step s (.push f c x)).state = s ∧
      ((f = true ∨ s.doc.body ≠ "") → (step s (.push f c x)).outcome = .refusedTrackedPath) := by
  have hr : ∃ o, preflight s f c = .stop (refuse s o []) ∧ ((f = true ∨ s.doc.body ≠ "") → o = .refusedTrackedPath) := by
    unfold preflight
    simp only [ht, hn, Bool.not_false, Bool.true_and, ite_true]
    by_cases he : (!f && s.doc.body == "") = true
    · refine ⟨.refusedEmptyBody, by simp [he], fun h => ?_⟩
      cases f <;> simp_all
    · exact ⟨.refusedTrackedPath, by simp [he], fun _ => rfl⟩
  obtain ⟨o, hp, ho⟩ := hr
  simp only [step_push, push_of_stop x hp, applyPush_refuse]
  exact ⟨trivial, trivial, ho⟩

/-! ## HTML entities -/

def pendingUnchanged (s : State) : Bool :=
  match s.saved.pendingPublish with
  | some pp => s.remote.body == pp.preBody && (if s.remote.isHtml then 1 else 2) == pp.preCT
  | none => false

def ppClear (s : State) : Prop :=
  s.saved.pendingPublish = none ∨ pendingUnchanged s = true

/-- The only ways `push` may write over a non-empty HTML body. -/
def htmlWriteAuthorized (s : State) (c : Option String) : Prop :=
  s.remote.locked = false ∧ s.doc.format ≠ .omitted ∧
    ((isRegHtml s.saved = true ∧ s.remote.body = s.saved.remoteBase ∧ ppClear s) ∨
     (isRegHtml s.saved = true ∧ ppClear s ∧ c = some s.remote.body) ∨
     (s.doc.format = .html ∧ s.remote.owner = s.user ∧ ppClear s ∧ c = some s.remote.body) ∨
     (∃ pp, s.saved.pendingPublish = some pp ∧ pp.user = s.user ∧ c = some s.remote.body ∧
       ((s.doc.format = .html ∧ pp.targetCT = 1) ∨ (s.doc.format = .markdown ∧ pp.targetCT = 2))))

theorem view_remote (s : State) (hid : s.doc.hasId = true) (hp : s.remote.present = true) :
    view s = { hasRemote := true, body := s.remote.body, ct := if s.remote.isHtml then 1 else 2,
               locked := s.remote.locked, owner := s.remote.owner, metaRev := s.remote.metaRev,
               saved := s.saved } := by
  simp [view, hid, hp]

theorem decide_html_auth (s : State) (c : Option String) (p : Plan)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true) (hh : s.remote.isHtml = true)
    (hb : s.remote.body ≠ "") (h : decideMode s (view s) c = .go p) :
    s.doc.format ≠ .omitted ∧
    ((isRegHtml s.saved = true ∧ s.remote.body = s.saved.remoteBase ∧ ppClear s) ∨
     (isRegHtml s.saved = true ∧ ppClear s ∧ c = some s.remote.body) ∨
     (s.doc.format = .html ∧ s.remote.owner = s.user ∧ ppClear s ∧ c = some s.remote.body) ∨
     (∃ pp, s.saved.pendingPublish = some pp ∧ pp.user = s.user ∧ c = some s.remote.body ∧
       ((s.doc.format = .html ∧ pp.targetCT = 1) ∨ (s.doc.format = .markdown ∧ pp.targetCT = 2)))) := by
  rw [view_remote s hid hp] at h
  unfold decideMode at h
  simp only [hh, ite_true] at h
  unfold ppClear pendingUnchanged
  cases hpp : s.saved.pendingPublish with
  | none =>
    simp only [hpp] at h
    repeat' split at h
    all_goals (cases h)
    all_goals (cases hf : s.doc.format <;> simp_all <;> by_cases hx : s.remote.body = s.saved.remoteBase <;> simp_all)
  | some pp =>
    simp only [hpp] at h
    repeat' split at h
    all_goals (cases h)
    all_goals (cases hf : s.doc.format <;> simp_all <;> by_cases hx : s.remote.body = s.saved.remoteBase <;> simp_all)

/-- Any write to, or change of, a non-empty HTML body is authorized (registered and unchanged,
confirmed, adopted by its owner, or a confirmed recovery of this user's own interrupted publish). -/
theorem no_unauthorized_html_write (s : State) (f : Bool) (c : Option String) (x : Fault)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true) (hh : s.remote.isHtml = true)
    (hb : s.remote.body ≠ "")
    (hw : (∃ e ∈ (step s (.push f c x)).effects, e.isWrite = true) ∨
      (step s (.push f c x)).state.remote.body ≠ s.remote.body ∨
      (step s (.push f c x)).state.remote.isHtml ≠ s.remote.isHtml) :
    htmlWriteAuthorized s c := by
  cases hpre : preflight s f c with
  | stop r =>
    obtain ⟨h1, h2, -⟩ := preflight_stop s f c r hpre
    simp only [step_push, applyPush, push_of_stop x hpre, h1] at hw
    rcases hw with ⟨e, he, hw⟩ | hw | hw
    · simp [h2 e he] at hw
    · exact absurd rfl hw
    · exact absurd rfl hw
  | go v p =>
    obtain ⟨-, hl, hd, -⟩ := preflight_go s f c v p hpre
    obtain ⟨hf, ha⟩ := decide_html_auth s c p hid hp hh hb hd
    exact ⟨by simpa [view, hid, hp] using hl, hf, ha⟩

theorem preflight_of_refuse (s : State) (f : Bool) (c : Option String) (o : Outcome)
    (hid : s.doc.hasId = true) (hl : (view s).locked = false) (hne : f = true ∨ s.doc.body ≠ "")
    (hd : decideMode s (view s) c = .refuse o) :
    preflight s f c = .stop (refuse s o [.getEntity]) := by
  have he : (!f && s.doc.body == "") = false := by cases f <;> simp_all
  simp [preflight, he, hid, hl, hd]

theorem stops_of_refuse (s : State) (f : Bool) (c : Option String) (o : Outcome)
    (hid : s.doc.hasId = true) (hd : decideMode s (view s) c = .refuse o) :
    ∃ r, preflight s f c = .stop r := by
  unfold preflight
  simp only [hid, hd]
  repeat' split
  all_goals simp_all

theorem refused_of_stop (s : State) (f : Bool) (c : Option String) (x : Fault) (r : PushOut)
    (h : preflight s f c = .stop r) :
    (∀ e ∈ (step s (.push f c x)).effects, e.isWrite = false) ∧
      (step s (.push f c x)).state.remote = s.remote ∧ (step s (.push f c x)).outcome ≠ .pushed := by
  obtain ⟨h1, h2, -, -, h5, -⟩ := preflight_stop s f c r h
  simp only [step_push, applyPush, push_of_stop x h]
  exact ⟨h2, h1, h5⟩

theorem decide_unregistered_html (s : State) (c : Option String)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true) (hh : s.remote.isHtml = true)
    (hb : s.remote.body ≠ "") (hr : isRegHtml s.saved = false) (hpp : s.saved.pendingPublish = none)
    (hc : c = none ∨ s.remote.owner ≠ s.user) :
    decideMode s (view s) c = .refuse .refusedHtml := by
  rw [view_remote s hid hp]
  unfold decideMode
  cases hf : s.doc.format <;> rcases hc with rfl | hc <;> simp_all

/-- An unregistered non-empty HTML entity is refused even with `--force`. -/
theorem unregistered_html_refuses_force (s : State) (f : Bool) (x : Fault)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true) (hh : s.remote.isHtml = true)
    (hb : s.remote.body ≠ "") (hl : s.remote.locked = false) (hr : isRegHtml s.saved = false)
    (hpp : s.saved.pendingPublish = none) (hne : f = true ∨ s.doc.body ≠ "") :
    (step s (.push f none x)) = ⟨s, .refusedHtml, [.getEntity]⟩ := by
  have hd := decide_unregistered_html s none hid hp hh hb hr hpp (Or.inl rfl)
  have hv : (view s).locked = false := by simp [view, hid, hp, hl]
  rw [step_push, push_of_stop x (preflight_of_refuse s f none _ hid hv hne hd), applyPush_refuse]

/-- A collaborator never adopts someone else's unregistered HTML entity, confirmed or not. -/
theorem collab_never_adopts_unregistered_html (s : State) (f : Bool) (c : Option String) (x : Fault)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true) (hh : s.remote.isHtml = true)
    (hb : s.remote.body ≠ "") (hl : s.remote.locked = false) (hr : isRegHtml s.saved = false)
    (hpp : s.saved.pendingPublish = none) (ho : s.remote.owner ≠ s.user)
    (hne : f = true ∨ s.doc.body ≠ "") :
    (step s (.push f c x)) = ⟨s, .refusedHtml, [.getEntity]⟩ := by
  have hd := decide_unregistered_html s c hid hp hh hb hr hpp (Or.inr ho)
  have hv : (view s).locked = false := by simp [view, hid, hp, hl]
  rw [step_push, push_of_stop x (preflight_of_refuse s f c _ hid hv hne hd), applyPush_refuse]

/-- Without an explicit `format:`, an HTML entity (non-empty, or registered) is never overwritten. -/
theorem omitted_format_never_overwrites_html (s : State) (f : Bool) (c : Option String) (x : Fault)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true) (hfmt : s.doc.format = .omitted)
    (hhtml : (s.remote.isHtml = true ∧ s.remote.body ≠ "") ∨ isRegHtml s.saved = true) :
    (∀ e ∈ (step s (.push f c x)).effects, e.isWrite = false) ∧
      (step s (.push f c x)).state.remote = s.remote ∧ (step s (.push f c x)).outcome ≠ .pushed := by
  have hd : ∃ o, decideMode s (view s) c = .refuse o := by
    rw [view_remote s hid hp]
    unfold decideMode
    simp only [hfmt]
    cases hpp : s.saved.pendingPublish <;> cases hh : s.remote.isHtml <;> simp_all <;>
      (repeat' split) <;> simp_all
  obtain ⟨o, hd⟩ := hd
  obtain ⟨r, hr⟩ := stops_of_refuse s f c o hid hd
  exact refused_of_stop s f c x r hr

/-- A deleted HTML body with a known non-empty base is not treated as a fresh entity. -/
theorem deleted_remote_html_not_treated_as_new (s : State) (f : Bool) (x : Fault)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true) (hh : s.remote.isHtml = true)
    (hb : s.remote.body = "") (hbase : s.saved.hasBase = true) (hrb : s.saved.remoteBase ≠ "")
    (hpc : s.saved.pendingCreate = false)
    (hf : f = false ∨ isRegHtml s.saved = true ∨ s.doc.format = .html) :
    (∀ e ∈ (step s (.push f none x)).effects, e.isWrite = false) ∧
      (step s (.push f none x)).state.remote = s.remote ∧ (step s (.push f none x)).outcome ≠ .pushed := by
  have hpre : ∃ r, preflight s f none = .stop r := by
    unfold preflight
    rw [view_remote s hid hp]
    unfold decideMode resuming
    simp only [hid, hh, hb, hbase, hpc]
    cases hpp : s.saved.pendingPublish <;> cases hfm : s.doc.format <;> cases hr : isRegHtml s.saved <;>
      cases hl : s.remote.locked <;> cases f <;> simp_all [mdPlan] <;> (repeat' split) <;> simp_all <;> (split at * <;> simp_all) <;> subst_vars <;> simp_all
  obtain ⟨r, hr⟩ := hpre
  exact refused_of_stop s f none x r hr

/-! ## What every push past preflight can do -/

/-- An existing sidecar is never replaced by different content. -/
def Keeps (old new : Option Sidecar) : Prop := ∀ c, old = some c → new = some c

theorem keeps_refl (o : Option Sidecar) : Keeps o o := fun _ h => h

theorem keeps_ok (old : Option Sidecar) (new : Sidecar) (h : sidecarOk old new = true) :
    Keeps old (some new) := by
  intro c hc
  subst hc
  simp [sidecarOk] at h
  rw [h]

/-- Facts about any `PushOut` that `proceed` returns. -/
structure Shape (s : State) (k : Ctx) (html : Bool) (r : PushOut) : Prop where
  effects : ∀ e ∈ r.effects, e ∈ k.pre ∨ e ∈ k.ups ∨ e = .getEntity ∨ ∃ ct b, e = .patchEntity ct b
  uploaded : r.uploadedSecret = true → k.secretNew = true
  secret : r.remote.secret = (k.r0.secret || r.uploadedSecret)
  hasId : r.hasId = true
  present : r.remote.present = k.r0.present
  rsc : Keeps s.remoteSidecar r.remoteSidecar
  bsc : Keeps s.baseSidecar r.baseSidecar
  htmlSc : html = true → r.remoteSidecar = s.remoteSidecar ∧ r.baseSidecar = s.baseSidecar
  conflict : r.outcome = .conflict → r.saved.pendingRemote.isSome = true
  fig : k.r0.fig = true → r.remote.fig = true
  tracked : k.tracked0 = true → r.pathTracked = true

theorem shape_mid (s : State) (k : Ctx) (html : Bool) (x : Fault) : Shape s k html (midOut s k x) where
  effects := by
    intro e he
    simp only [midOut, Ctx.regetEffs, List.mem_append] at he
    rcases he with (h | h) | h
    · exact Or.inl h
    · exact Or.inr (Or.inl h)
    · split at h <;> simp_all
  uploaded := id
  secret := by unfold midOut latestOf; split <;> (try split) <;> rfl
  hasId := rfl
  present := by unfold midOut latestOf; split <;> (try split) <;> rfl
  rsc := keeps_refl _
  bsc := keeps_refl _
  htmlSc := fun _ => ⟨rfl, rfl⟩
  conflict := by simp [midOut]
  fig h := by unfold midOut latestOf; split <;> (try split) <;> simp [h]
  tracked := id

theorem shape_outcome {s : State} {k : Ctx} {html : Bool} {r : PushOut} (o : Outcome)
    (h : Shape s k html r) (ho : o ≠ .conflict) : Shape s k html { r with outcome := o } :=
  ⟨h.effects, h.uploaded, h.secret, h.hasId, h.present, h.rsc, h.bsc, h.htmlSc, fun hc => absurd hc ho, h.fig,
    h.tracked⟩

theorem shape_conflictOut {s : State} {k : Ctx} {r : PushOut} (sv : Saved) (b : String)
    (h : Shape s k false r) :
    Shape s k false (conflictOut s sv b r) := by
  unfold conflictOut
  split
  · next sv' rs bs heq =>
    unfold raiseConflict at heq
    dsimp only at heq
    split at heq
    · next hok =>
      cases heq
      simp only [Bool.and_eq_true] at hok
      exact ⟨h.effects, h.uploaded, h.secret, h.hasId, h.present, keeps_ok _ _ hok.1, keeps_ok _ _ hok.2,
        (fun h => nomatch h), fun _ => rfl, h.fig, h.tracked⟩
    · cases heq
  · exact shape_outcome _ h (by decide)

theorem shape_regetStop (s : State) (v : View) (p : Plan) (f : Bool) (c : Option String) (k : Ctx)
    (x : Fault) (r : PushOut) (h : regetStop s v p f c k x = some r) : Shape s k p.html r := by
  have hm := shape_mid s k p.html x
  unfold regetStop at h
  dsimp only at h
  repeat' split at h
  all_goals (cases h)
  all_goals first
    | exact shape_outcome _ hm (by decide)
    | (have hp : p.html = false := by simp_all
       rw [hp] at hm ⊢
       exact shape_conflictOut _ _ hm)

theorem shape_like_mid {s : State} {k : Ctx} {html : Bool} {x : Fault} (r : PushOut)
    (hm : Shape s k html (midOut s k x))
    (he : r.effects = (midOut s k x).effects ∨ ∃ ct b, r.effects = (midOut s k x).effects ++ [.patchEntity ct b])
    (hu : r.uploadedSecret = (midOut s k x).uploadedSecret)
    (hs : r.remote.secret = (midOut s k x).remote.secret)
    (hf : r.remote.fig = (midOut s k x).remote.fig)
    (hp : r.remote.present = (midOut s k x).remote.present) (hi : r.hasId = true)
    (hr : r.remoteSidecar = s.remoteSidecar) (hb : r.baseSidecar = s.baseSidecar)
    (ho : r.outcome ≠ .conflict) (ht : k.tracked0 = true → r.pathTracked = true) : Shape s k html r where
  effects e h := by
    rcases he with he | ⟨ct, b, he⟩
    · exact hm.effects e (he ▸ h)
    · rw [he, List.mem_append, List.mem_singleton] at h
      rcases h with h | h
      · exact hm.effects e h
      · exact Or.inr (Or.inr (Or.inr ⟨ct, b, h⟩))
  uploaded h := hm.uploaded (hu ▸ h)
  secret := by rw [hs, hu]; exact hm.secret
  hasId := hi
  present := by rw [hp]; exact hm.present
  rsc := hr ▸ keeps_refl _
  bsc := hb ▸ keeps_refl _
  htmlSc _ := ⟨hr, hb⟩
  conflict h := absurd h ho
  fig h := by rw [hf]; exact hm.fig h
  tracked := ht

theorem shape_finish (s : State) (v : View) (p : Plan) (k : Ctx) (x : Fault) :
    Shape s k p.html (finishPush s v p k x) := by
  have hm := shape_mid s k p.html x
  unfold finishPush
  dsimp only
  split
  all_goals (try split)
  all_goals refine shape_like_mid _ hm ?_ rfl rfl rfl rfl rfl rfl rfl (by simp [midOut]) (fun h => by simp [h])
  all_goals first
    | exact Or.inr ⟨_, _, rfl⟩
    | exact Or.inl (List.append_nil _)

theorem shape_proceed (s : State) (v : View) (p : Plan) (f : Bool) (c : Option String) (x : Fault) :
    Shape s (mkCtx s v p) p.html (proceed s v p f c x) := by
  unfold proceed
  dsimp only
  split
  · next u _ hu =>
    refine ⟨?_, (fun h => nomatch h), by simp, rfl, rfl, keeps_refl _, keeps_refl _, fun _ => ⟨rfl, rfl⟩,
      (fun h => nomatch h), id, id⟩
    intro e he
    simp only [List.mem_append, List.mem_singleton] at he
    rcases he with h | rfl
    · exact Or.inl h
    · exact Or.inr (Or.inl (by rw [hu]; simp))
  · split
    · next r hr => exact shape_regetStop s v p f c _ _ r hr
    · exact shape_finish s v p _ _

/-! ## What every push can do -/

theorem decideMode_ne_conflict (s : State) (v : View) (c : Option String) (o : Outcome)
    (h : decideMode s v c = .refuse o) : o ≠ .conflict := by
  unfold decideMode at h
  dsimp only at h
  repeat' split at h
  all_goals (try cases h) <;> simp_all

/-- With `format: html`, or for a registered HTML entity, an approved push publishes HTML. -/
theorem decideMode_html (s : State) (v : View) (c : Option String) (p : Plan)
    (hh : s.doc.format = .html ∨ (v.hasRemote = true ∧ isRegHtml v.saved = true))
    (h : decideMode s v c = .go p) : p.html = true := by
  unfold decideMode at h
  dsimp only at h
  repeat' split at h
  all_goals (try cases h)
  all_goals (try rfl)
  all_goals (rcases hh with hh | ⟨hh1, hh2⟩ <;> simp_all)

theorem conflictOut_keeps (s : State) (sv : Saved) (b : String) (base : PushOut)
    (hr : base.remoteSidecar = s.remoteSidecar) (hb : base.baseSidecar = s.baseSidecar) :
    Keeps s.remoteSidecar (conflictOut s sv b base).remoteSidecar ∧
      Keeps s.baseSidecar (conflictOut s sv b base).baseSidecar ∧
      ((conflictOut s sv b base).outcome = .conflict →
        (conflictOut s sv b base).saved.pendingRemote.isSome = true) := by
  unfold conflictOut
  split
  · next sv' rs bs heq =>
    unfold raiseConflict at heq
    dsimp only at heq
    split at heq
    · next hok =>
      cases heq
      simp only [Bool.and_eq_true] at hok
      exact ⟨keeps_ok _ _ hok.1, keeps_ok _ _ hok.2, fun _ => rfl⟩
    · cases heq
  · simp only [hr, hb]
    exact ⟨keeps_refl _, keeps_refl _, fun h => nomatch h⟩

theorem preflight_stop_sidecars (s : State) (f : Bool) (c : Option String) (r : PushOut)
    (h : preflight s f c = .stop r) :
    Keeps s.remoteSidecar r.remoteSidecar ∧ Keeps s.baseSidecar r.baseSidecar ∧
      (r.outcome = .conflict → r.saved.pendingRemote.isSome = true) ∧
      ((r.remoteSidecar = s.remoteSidecar ∧ r.baseSidecar = s.baseSidecar) ∨
        ∃ p, decideMode s (view s) c = .go p ∧ p.html = false) := by
  unfold preflight at h
  dsimp only at h
  repeat' split at h
  all_goals (cases h)
  all_goals first
    | (refine ⟨keeps_refl _, keeps_refl _, fun h => absurd h ?_, Or.inl ⟨rfl, rfl⟩⟩
       simp only [refuse]
       first
         | decide
         | exact decideMode_ne_conflict _ _ _ _ (by assumption))
    | (obtain ⟨h1, h2, h3⟩ := conflictOut_keeps s (view s).saved (view s).body
         (refuse s .conflict _) rfl rfl
       exact ⟨h1, h2, h3, Or.inr ⟨_, by assumption, by simp_all⟩⟩)

theorem view_of_id (s : State) (hi : s.doc.hasId = true) :
    (view s).hasRemote = true ∧ (view s).saved = s.saved := by
  simp only [view, hi, ite_true]; split <;> exact ⟨rfl, rfl⟩

/-- Facts about any `push`, whatever the preflight decided and whatever fault hits it. -/
structure PushFacts (s : State) (c : Option String) (r : PushOut) : Prop where
  secretOk : (Effect.uploadSecret ∈ r.effects ∨ r.uploadedSecret = true) → secretApproved s (view s) = true
  rsc : Keeps s.remoteSidecar r.remoteSidecar
  bsc : Keeps s.baseSidecar r.baseSidecar
  conflict : r.outcome = .conflict → r.saved.pendingRemote.isSome = true
  keepSecret : s.doc.hasId = true → s.remote.secret = true → r.remote.secret = true
  keepFig : s.doc.hasId = true → s.remote.fig = true → r.remote.fig = true
  secretFrom : r.remote.secret = true → s.remote.secret = true ∨ r.uploadedSecret = true
  present : r.hasId = true → (s.doc.hasId = true → s.remote.present = true) → r.remote.present = true
  html : (s.doc.format = .html ∨ (s.doc.hasId = true ∧ isRegHtml s.saved = true)) →
    r.remoteSidecar = s.remoteSidecar ∧ r.baseSidecar = s.baseSidecar

theorem push_facts (s : State) (f : Bool) (c : Option String) (x : Fault) :
    PushFacts s c (push s f c x) := by
  cases hpre : preflight s f c with
  | stop r =>
    rw [push_of_stop x hpre]
    obtain ⟨h1, h2, h3, h4, -⟩ := preflight_stop s f c r hpre
    obtain ⟨k1, k2, k3, k4⟩ := preflight_stop_sidecars s f c r hpre
    refine ⟨?_, k1, k2, k3, fun _ h => h1 ▸ h, fun _ h => h1 ▸ h, fun h => Or.inl (h1 ▸ h), ?_, ?_⟩
    · rintro (h | h)
      · have := h2 _ h; simp [Effect.isWrite] at this
      · simp [h3] at h
    · intro hi hp
      rw [h1]; exact hp (h4 ▸ hi)
    · intro hh
      rcases k4 with k4 | ⟨p, hd, hp⟩
      · exact k4
      · have : p.html = true := decideMode_html s (view s) c p
          (by rcases hh with hh | ⟨hi, hr⟩
              · exact Or.inl hh
              · exact Or.inr ⟨(view_of_id s hi).1, (view_of_id s hi).2 ▸ hr⟩) hd
        simp_all
  | go v p =>
    rw [push_of_go x hpre]
    obtain ⟨rfl, -, hd, -⟩ := preflight_go s f c v p hpre
    have sh := shape_proceed s (view s) p f c x
    have hpre' : Effect.uploadSecret ∉ (mkCtx s (view s) p).pre := by
      simp only [mkCtx]; split <;> (try split) <;> simp
    have hups : Effect.uploadSecret ∈ (mkCtx s (view s) p).ups → (mkCtx s (view s) p).secretNew = true := by
      simp only [Ctx.ups, uploadEffects]; split <;> split <;> simp_all
    have hsn : (mkCtx s (view s) p).secretNew = true → secretApproved s (view s) = true := by
      simp only [mkCtx, Bool.and_eq_true]; exact fun h => h.1
    refine ⟨?_, sh.rsc, sh.bsc, sh.conflict, ?_, fun hi hf => sh.fig (by simp [mkCtx, hi, hf]), ?_, ?_, ?_⟩
    · rintro (h | h)
      · rcases sh.effects _ h with h | h | h | ⟨_, _, h⟩
        · exact absurd h hpre'
        · exact hsn (hups h)
        · cases h
        · cases h
      · exact hsn (sh.uploaded h)
    · intro hi hs
      rw [sh.secret]; simp [mkCtx, hi, hs]
    · intro h
      rw [sh.secret] at h
      cases hu : (proceed s (view s) p f c x).uploadedSecret
      · rw [hu] at h; cases hi : s.doc.hasId <;> simp_all [mkCtx]
      · exact Or.inr rfl
    · intro _ hp
      rw [sh.present]; cases hi : s.doc.hasId <;> simp_all [mkCtx]
    · intro hh
      apply sh.htmlSc
      apply decideMode_html s (view s) c p _ hd
      rcases hh with hh | ⟨hi, hr⟩
      · exact Or.inl hh
      · exact Or.inr ⟨(view_of_id s hi).1, (view_of_id s hi).2 ▸ hr⟩

/-! ## Local body -/

/-- `push` never changes the local body, format, `listed`, or category; it only adds an `id` (and
the keys written with it). -/
theorem push_preserves_local_body (s : State) (f : Bool) (c : Option String) (x : Fault) :
    (step s (.push f c x)).state.doc.body = s.doc.body ∧ (step s (.push f c x)).state.doc.format = s.doc.format ∧
      (step s (.push f c x)).state.doc.listed = s.doc.listed ∧
      (step s (.push f c x)).state.doc.metaRev = s.doc.metaRev :=
  ⟨rfl, rfl, rfl, rfl⟩

theorem html_pull_cases (s : State)
    (hh : isRegHtml s.saved = true ∨ (s.remote.present = true ∧ s.remote.isHtml = true ∧ s.remote.body ≠ "")) :
    s.doc.hasId = false ∨ isRegHtml s.saved = true ∨ ((view s).ct == 1 && (view s).body != "") = true := by
  cases hi : s.doc.hasId
  · exact Or.inl rfl
  · rcases hh with hh | ⟨hp, hx, hb⟩
    · exact Or.inr (Or.inl hh)
    · simp [view, hi, hp, hx, hb]

/-- `pull` of an HTML entity (registered, or unregistered and non-empty) never touches the local
body, format, `listed`, or `id`; it may only merge the category. -/
theorem html_pull_never_mutates_local_body (s : State)
    (hh : isRegHtml s.saved = true ∨ (s.remote.present = true ∧ s.remote.isHtml = true ∧ s.remote.body ≠ "")) :
    ∃ m o, (step s .pull).state.doc = { s.doc with metaRev := m, order := o } := by
  have hv := html_pull_cases s hh
  simp only [step, pull]
  repeat' split
  all_goals first
    | exact ⟨_, _, rfl⟩
    | (exfalso; simp_all)

/-- `pull` of an HTML entity keeps the recorded bases (no HTML body is ever pulled into a base). -/
theorem html_pull_preserves_body_base (s : State)
    (hh : isRegHtml s.saved = true ∨ (s.remote.present = true ∧ s.remote.isHtml = true ∧ s.remote.body ≠ "")) :
    (∃ m, (step s .pull).state.saved = { s.saved with metaRev := m }) ∧
      (step s .pull).state.remote = s.remote ∧
      (step s .pull).state.remoteSidecar = s.remoteSidecar ∧
      (step s .pull).state.baseSidecar = s.baseSidecar := by
  have hv := html_pull_cases s hh
  simp only [step, pull]
  repeat' split
  all_goals first
    | exact ⟨⟨_, rfl⟩, rfl, rfl, rfl⟩
    | (exfalso; simp_all)

/-! ## Attachments -/

/-- A remote-linked `secret.csv` that is not listed under `attachments:` is never uploaded, by any
event, under any fault. -/
theorem no_unauthorized_remote_linked_upload (s : State) (ev : Event)
    (hl : isSecretRemoteLinked s = true) (hn : s.doc.listed = false) :
    Effect.uploadSecret ∉ (step s ev).effects ∧ (step s ev).state.secretUploaded = s.secretUploaded := by
  have ha : secretApproved s (view s) = false := by
    unfold isSecretRemoteLinked at hl
    simp [secretApproved, hn, hl]
  cases ev with
  | push f c x =>
    have pf := push_facts s f c x
    simp only [step_push, applyPush]
    refine ⟨fun h => ?_, ?_⟩
    · simp [pf.secretOk (Or.inl h)] at ha
    · cases hu : (push s f c x).uploadedSecret
      · simp
      · simp [pf.secretOk (Or.inr hu)] at ha
  | pull =>
    simp only [step, pull]
    repeat' split
    all_goals simp
  | mergeResolved =>
    simp only [step, merge]
    repeat' split
    all_goals simp
  | _ =>
    simp only [step, webUpdate, ok, skip]
    repeat' split
    all_goals simp

/-- No event ever removes an Attachment (`secret.csv` or `fig.png`) from the Entity a Document is
bound to. (`Effect` has no delete call at all; this also rules out losing one by replacing the
Entity's state.) -/
theorem attachments_never_deleted (s : State) (ev : Event) (hid : s.doc.hasId = true) :
    (s.remote.secret = true → (step s ev).state.remote.secret = true) ∧
      (s.remote.fig = true → (step s ev).state.remote.fig = true) := by
  cases ev with
  | push f c x => exact ⟨(push_facts s f c x).keepSecret hid, (push_facts s f c x).keepFig hid⟩
  | pull =>
    constructor <;> intro h <;> simp only [step, pull] <;> repeat' split
    all_goals simp [h]
  | mergeResolved =>
    constructor <;> intro h <;> simp only [step, merge] <;> repeat' split
    all_goals simp [h]
  | _ =>
    constructor <;> intro h <;> simp only [step, webUpdate, ok, skip] <;> repeat' split
    all_goals simp [h]

/-! ## Sidecars -/

theorem raiseConflict_some {s : State} {sv sv' : Saved} {b : String} {rs bs : Sidecar}
    (h : raiseConflict s sv b = some (sv', rs, bs)) :
    Keeps s.remoteSidecar (some rs) ∧ Keeps s.baseSidecar (some bs) ∧ sv'.pendingRemote = some b := by
  unfold raiseConflict at h
  dsimp only at h
  split at h
  · next hok =>
    cases h
    simp only [Bool.and_eq_true] at hok
    exact ⟨keeps_ok _ _ hok.1, keeps_ok _ _ hok.2, rfl⟩
  · cases h

/-- An existing `.remote.md` / `.base.md` sidecar is never overwritten with different content; only
`merge` (after the user resolves) or moving to another machine clears it. -/
theorem no_sidecar_clobber (s : State) (ev : Event)
    (hm : ev ≠ .mergeResolved) (hw : ∀ u, ev ≠ .switchMachine u) :
    Keeps s.remoteSidecar (step s ev).state.remoteSidecar ∧ Keeps s.baseSidecar (step s ev).state.baseSidecar := by
  cases ev with
  | push f c x => exact ⟨(push_facts s f c x).rsc, (push_facts s f c x).bsc⟩
  | pull =>
    simp only [step, pull]
    repeat' split
    all_goals first
      | exact ⟨keeps_refl _, keeps_refl _⟩
      | (have := raiseConflict_some ‹_›; exact ⟨this.1, this.2.1⟩)
      | (exact ⟨keeps_ok _ _ (by assumption), keeps_refl _⟩)
  | mergeResolved => exact absurd rfl hm
  | switchMachine u => exact absurd rfl (hw u)
  | _ =>
    simp only [step, webUpdate, ok, skip]
    repeat' split
    all_goals exact ⟨keeps_refl _, keeps_refl _⟩

/-- Neither pushing with `format: html` nor any event on a registered HTML entity creates the
Markdown conflict sidecars. -/
theorem html_never_creates_markdown_sidecars (s : State) (ev : Event)
    (hh : (s.doc.format = .html ∧ ∃ f c x, ev = .push f c x) ∨ (s.doc.hasId = true ∧ isRegHtml s.saved = true))
    (hr : s.remoteSidecar = none) (hb : s.baseSidecar = none) :
    (step s ev).state.remoteSidecar = none ∧ (step s ev).state.baseSidecar = none := by
  rcases hh with ⟨hf, f, c, x, rfl⟩ | ⟨hi, hreg⟩
  · have := (push_facts s f c x).html (Or.inl hf)
    simp only [step_push, applyPush]
    rw [this.1, this.2]; exact ⟨hr, hb⟩
  · cases ev with
    | push f c x =>
      have := (push_facts s f c x).html (Or.inr ⟨hi, hreg⟩)
      simp only [step_push, applyPush]
      rw [this.1, this.2]; exact ⟨hr, hb⟩
    | pull =>
      simp only [step, pull]
      repeat' split
      all_goals simp_all
    | mergeResolved =>
      simp only [step, merge]
      repeat' split
      all_goals simp_all
    | _ =>
      simp only [step, webUpdate, ok, skip]
      repeat' split
      all_goals simp [hr, hb]

/-! ## Conflicts and the reachable-state invariant -/

theorem outcome_conflict (s : State) (ev : Event) (h : (step s ev).outcome = .conflict) :
    (step s ev).state.saved.pendingRemote.isSome = true := by
  cases ev with
  | push f c x => exact (push_facts s f c x).conflict h
  | pull =>
    simp only [step, pull] at h ⊢
    repeat' split
    all_goals first
      | (simp [(raiseConflict_some ‹_›).2.2]; done)
      | simp_all
  | mergeResolved =>
    simp only [step, merge] at h
    repeat' split at h
    all_goals cases h
  | _ =>
    simp only [step, webUpdate, ok, skip] at h
    repeat' split at h
    all_goals cases h

/-- A conflict records `pending_remote`, which ends resume mode: the next push compares against the
recorded remote base again instead of trusting its own interrupted PATCH. -/
theorem conflict_ends_resume (s : State) (ev : Event) (h : (step s ev).outcome = .conflict) :
    (step s ev).state.saved.pendingRemote.isSome = true ∧
      resuming (step s ev).state (step s ev).state.saved = false := by
  have hp := outcome_conflict s ev h
  refine ⟨hp, ?_⟩
  simp only [resuming, Option.isNone]
  split <;> simp_all

/-- Holds in every reachable state: a Document with an `id` names an existing Entity, and an
Attachment on the remote was uploaded by an approved push. -/
def Inv (s : State) : Prop :=
  (s.doc.hasId = true → s.remote.present = true) ∧ (s.remote.secret = true → s.secretUploaded = true)

theorem inv_init : Inv State.init := by simp [Inv, State.init]

theorem inv_step (s : State) (ev : Event) (h : Inv s) : Inv (step s ev).state := by
  obtain ⟨h1, h2⟩ := h
  cases ev with
  | push f c x =>
    have pf := push_facts s f c x
    simp only [Inv, step_push, applyPush, Bool.or_eq_true]
    refine ⟨(pf.present · h1), fun hs => ?_⟩
    rcases pf.secretFrom hs with hs | hs
    · exact Or.inl (h2 hs)
    · exact Or.inr hs
  | pull =>
    simp only [Inv, step, pull]
    repeat' split
    all_goals exact ⟨h1, h2⟩
  | mergeResolved =>
    simp only [Inv, step, merge]
    repeat' split
    all_goals exact ⟨h1, h2⟩
  | _ =>
    simp only [Inv, step, webUpdate, ok, skip]
    repeat' split
    all_goals simp_all

theorem inv_runTrace (s : State) (evs : List Event) (h : Inv s) : Inv (runTrace s evs) := by
  induction evs generalizing s with
  | nil => exact h
  | cons ev evs ih => exact ih _ (inv_step s ev h)

theorem inv_reachable (evs : List Event) : Inv (runTrace State.init evs) :=
  inv_runTrace _ evs inv_init

/-! ## The pre-PATCH re-GET, `--confirm-remote`, and crash recovery -/

theorem mkCtx_no_patch (s : State) (v : View) (p : Plan) (ct : Nat) (b : String) :
    Effect.patchEntity ct b ∉ (mkCtx s v p).pre ++ (mkCtx s v p).ups ++ (mkCtx s v p).regetEffs := by
  simp only [mkCtx, Ctx.ups, Ctx.regetEffs, uploadEffects, List.mem_append]
  repeat' split
  all_goals simp

theorem regetStop_effects (s : State) (v : View) (p : Plan) (f : Bool) (c : Option String) (k : Ctx)
    (x : Fault) (r : PushOut) (h : regetStop s v p f c k x = some r) : r.effects = (midOut s k x).effects := by
  unfold regetStop at h
  dsimp only at h
  repeat' split at h
  all_goals (cases h)
  all_goals first
    | rfl
    | (unfold conflictOut; split <;> rfl)

theorem finishPush_effects (s : State) (v : View) (p : Plan) (k : Ctx) (x : Fault) :
    (finishPush s v p k x).effects =
      k.pre ++ k.ups ++ k.regetEffs ++ (if k.unchanged then [] else [Effect.patchEntity p.target k.sent]) := by
  unfold finishPush
  dsimp only
  split
  · simp_all
  · split <;> rfl

/-- A push that PATCHes passed every check of the pre-PATCH re-GET and changed something. -/
theorem proceed_patch (s : State) (v : View) (p : Plan) (f : Bool) (c : Option String) (x : Fault)
    (ct : Nat) (b : String) (h : Effect.patchEntity ct b ∈ (proceed s v p f c x).effects) :
    regetStop s v p f c (mkCtx s v p) x = none ∧ (mkCtx s v p).unchanged = false := by
  have hn := mkCtx_no_patch s v p ct b
  unfold proceed at h
  dsimp only at h
  split at h
  · next u _ hu =>
    exfalso
    simp only [List.mem_append, List.mem_singleton] at h hn
    rcases h with h | h
    · exact hn (Or.inl (Or.inl h))
    · exact hn (Or.inl (Or.inr (by rw [hu, h]; simp)))
  · split at h
    · next r hr =>
      rw [regetStop_effects s v p f c _ _ r hr] at h
      simp only [midOut] at h
      exact absurd h hn
    · next hr =>
      refine ⟨hr, ?_⟩
      rw [finishPush_effects] at h
      cases hu : (mkCtx s v p).unchanged
      · rfl
      · simp only [hu, ite_true, List.append_nil] at h
        exact absurd h hn

theorem regetStop_none (s : State) (v : View) (p : Plan) (f : Bool) (c : Option String) (k : Ctx)
    (x : Fault) (hk : k.reget = true) (h : regetStop s v p f c k x = none) :
    (latestOf k x).locked = false ∧ (p.adopting = true → p.html = true → (latestOf k x).owner = s.user) ∧
      (p.html = true →
        (if (latestOf k x).isHtml then 1 else 2) = k.ct0 ∧ (latestOf k x).body = k.body0 ∧
          (c = none ∨ c = some (latestOf k x).body)) := by
  unfold regetStop at h
  simp only [hk, Bool.not_true, Bool.false_eq_true, ite_false] at h
  repeat' split at h
  all_goals first
    | (cases h; done)
    | (cases c <;> simp_all)

theorem decideMode_adopting (s : State) (v : View) (c : Option String) (p : Plan)
    (h : decideMode s v c = .go p) (ha : p.adopting = true) : p.html = true := by
  unfold decideMode at h
  dsimp only at h
  repeat' split at h
  all_goals (try cases h)
  all_goals simp_all [mdPlan]

/-- Every PATCH that follows a pre-PATCH re-GET is backed by it: the Entity is still unlocked, an
adopted HTML entity is still the user's, and an HTML publish sees the same mode and body it decided
on, bound to `--confirm-remote` when one is given. -/
theorem patch_respects_pre_patch_reget (s : State) (f : Bool) (c : Option String) (x : Fault) (v : View)
    (p : Plan) (hpre : preflight s f c = .go v p) (ct : Nat) (b : String)
    (hpatch : Effect.patchEntity ct b ∈ (step s (.push f c x)).effects)
    (hr : (mkCtx s v p).reget = true) :
    (latestOf (mkCtx s v p) x).locked = false ∧
      (p.adopting = true → (latestOf (mkCtx s v p) x).owner = s.user) ∧
      (p.html = true →
        (if (latestOf (mkCtx s v p) x).isHtml then 1 else 2) = (mkCtx s v p).ct0 ∧
        (latestOf (mkCtx s v p) x).body = (mkCtx s v p).body0 ∧
        (c = none ∨ c = some (latestOf (mkCtx s v p) x).body)) := by
  simp only [step_push, applyPush, push_of_go x hpre] at hpatch
  obtain ⟨hn, -⟩ := proceed_patch s v p f c x ct b hpatch
  obtain ⟨rfl, -, hd, -⟩ := preflight_go s f c v p hpre
  obtain ⟨h1, h2, h3⟩ := regetStop_none s (view s) p f c _ x hr hn
  exact ⟨h1, fun ha => h2 ha (decideMode_adopting s (view s) c p hd ha), h3⟩

theorem preflight_go_html_confirm (s : State) (f : Bool) (c : Option String) (v : View) (p : Plan)
    (h : preflight s f c = .go v p) (hh : p.html = true) (hr : v.hasRemote = true) :
    c = none ∨ c = some v.body := by
  unfold preflight at h
  dsimp only at h
  repeat' split at h
  all_goals (cases h)
  all_goals (cases c <;> simp_all)

theorem decide_pp_changed_html (s : State) (c : Option String) (p : Plan) (pp : PendingPublish)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true) (hpp : s.saved.pendingPublish = some pp)
    (hu : pendingUnchanged s = false) (h : decideMode s (view s) c = .go p) : p.html = true := by
  rw [view_remote s hid hp] at h
  unfold decideMode at h
  unfold pendingUnchanged at hu
  simp only [hpp] at h hu
  repeat' split at h
  all_goals first
    | (cases h; rfl)
    | (cases h; done)
    | (exfalso; simp_all)

/-- `--confirm-remote` binds an HTML publish (or a revert of a registered HTML entity, or a recovery
of an interrupted one) to the body the user saw: a PATCH happens only when the confirmed body is both
the remote body the push started from and the body its pre-PATCH re-GET returned. -/
theorem stale_confirm_blocks_html_patch (s : State) (f : Bool) (c : Option String) (x : Fault) (h : String)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true)
    (hflow : s.doc.format = .html ∨ isRegHtml s.saved = true ∨
      (s.saved.pendingPublish.isSome = true ∧ pendingUnchanged s = false))
    (hc : c = some h) (ct : Nat) (b : String)
    (hpatch : Effect.patchEntity ct b ∈ (step s (.push f c x)).effects) :
    ∃ p, preflight s f c = .go (view s) p ∧ p.html = true ∧ h = s.remote.body ∧
      h = (latestOf (mkCtx s (view s) p) x).body := by
  cases hpre : preflight s f c with
  | stop r =>
    obtain ⟨-, h2, -⟩ := preflight_stop s f c r hpre
    simp only [step_push, applyPush, push_of_stop x hpre] at hpatch
    have := h2 _ hpatch
    simp [Effect.isWrite] at this
  | go v p =>
    obtain ⟨rfl, -, hd, -⟩ := preflight_go s f c v p hpre
    have hh : p.html = true := by
      rcases hflow with hf | hr | ⟨hs, hu⟩
      · exact decideMode_html s (view s) c p (Or.inl hf) hd
      · exact decideMode_html s (view s) c p (Or.inr ⟨(view_of_id s hid).1, (view_of_id s hid).2 ▸ hr⟩) hd
      · obtain ⟨pp, hpp⟩ := Option.isSome_iff_exists.mp hs
        exact decide_pp_changed_html s c p pp hid hp hpp hu hd
    have hpatch' := hpatch
    simp only [step_push, applyPush, push_of_go x hpre] at hpatch'
    obtain ⟨hn, hu⟩ := proceed_patch s (view s) p f c x ct b hpatch'
    have hr : (mkCtx s (view s) p).reget = true := by
      show (!(mkCtx s (view s) p).unchanged && _) = true
      simp [hu, hh]
    obtain ⟨-, -, h3⟩ := regetStop_none s (view s) p f c _ x hr hn
    obtain ⟨-, -, h3⟩ := h3 hh
    have h0 := preflight_go_html_confirm s f c (view s) p hpre hh (view_of_id s hid).1
    rw [view_remote s hid hp] at h0
    subst hc
    refine ⟨p, rfl, hh, ?_, ?_⟩
    · simpa using h0
    · simpa using h3

theorem preflight_refuse_of_decide (s : State) (f : Bool) (c : Option String) (o : Outcome)
    (hid : s.doc.hasId = true) (hd : decideMode s (view s) c = .refuse o) :
    ∃ o' g, preflight s f c = .stop (refuse s o' g) ∧ ∀ e ∈ g, e.isWrite = false := by
  unfold preflight
  simp only [hid, hd]
  repeat' split
  all_goals first
    | exact ⟨_, _, rfl, by simp [Effect.isWrite]⟩
    | simp_all

/-- An interrupted publish whose remote has moved on is recovered only by the user who started it,
confirming the current remote body, in the same direction; any other push writes nothing and keeps
`pending_publish`. -/
theorem pending_publish_recovery_guarded (s : State) (f : Bool) (c : Option String) (x : Fault)
    (pp : PendingPublish) (hid : s.doc.hasId = true) (hp : s.remote.present = true)
    (hpp : s.saved.pendingPublish = some pp)
    (hch : ¬(s.remote.body = pp.preBody ∧ (if s.remote.isHtml then 1 else 2) = pp.preCT))
    (hno : ¬(pp.user = s.user ∧ c = some s.remote.body ∧
      ((s.doc.format = .html ∧ pp.targetCT = 1) ∨ (s.doc.format = .markdown ∧ pp.targetCT = 2)))) :
    (∀ e ∈ (step s (.push f c x)).effects, e.isWrite = false) ∧
      (step s (.push f c x)).state.saved.pendingPublish = some pp := by
  have hd : decideMode s (view s) c = .refuse .refusedPendingPublish := by
    rw [view_remote s hid hp]
    unfold decideMode
    simp only [hpp]
    repeat' split
    all_goals first
      | rfl
      | (exfalso; cases hf : s.doc.format <;> cases hx : s.remote.isHtml <;> simp_all)
  obtain ⟨o, g, hpre, hg⟩ := preflight_refuse_of_decide s f c _ hid hd
  rw [step_push, push_of_stop x hpre, applyPush_refuse]
  exact ⟨hg, hpp⟩

/-- #131: once a push of a Document without `id` gets as far as creating an Entity (interrupted or
not), its path is tracked, so a re-run cannot create a duplicate Entity. -/
theorem interrupted_create_tracks_path (s : State) (f : Bool) (c : Option String) (x : Fault)
    (hn : s.doc.hasId = false)
    (ho : (step s (.push f c x)).outcome = .interrupted ∨ (step s (.push f c x)).outcome = .pushed) :
    (step s (.push f c x)).state.pathTracked = true := by
  cases hpre : preflight s f c with
  | stop r =>
    obtain ⟨-, -, -, -, h5, h6⟩ := preflight_stop s f c r hpre
    simp only [step_push, applyPush, push_of_stop x hpre] at ho
    rcases ho with ho | ho
    · exact absurd ho h6
    · exact absurd ho h5
  | go v p =>
    obtain ⟨rfl, -⟩ := preflight_go s f c v p hpre
    simp only [step_push, applyPush, push_of_go x hpre]
    exact (shape_proceed s (view s) p f c x).tracked (by simp [mkCtx, hn])

end Elport
