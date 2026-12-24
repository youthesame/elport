import Elport.Kernel

/-!
# Safety theorems for the unified bidirectional sync kernel

Every theorem quantifies over all states and events of `Elport.Kernel` (all faults included);
the Go differential tests tie the kernel to `sync.Push`, `sync.Pull`, and `sync.Merge`.
-/

namespace Elport

theorem step_push (s : State) (f y : Bool) (x : Fault) :
    step s (.push f y x) = applyPush s (push s f y x) := rfl

theorem applyPush_refuse (s : State) (o : Outcome) (g : List Effect) :
    applyPush s (refuse s o g) = ⟨s, o, g⟩ := by
  rcases s with ⟨⟨⟩, _, _, _, _, _, _⟩
  simp [applyPush, refuse]

theorem conflictOut_eq (s : State) (sv : Saved) (b : String) (ct : Nat) (base : PushOut) :
    ∃ sv' rsc bsc o, conflictOut s sv b ct base =
      { base with saved := sv', remoteSidecar := rsc, baseSidecar := bsc, outcome := o } ∧
      (o = .conflict ∨ o = .refusedSidecar) := by
  unfold conflictOut
  split
  · exact ⟨_, _, _, _, rfl, Or.inl rfl⟩
  · exact ⟨base.saved, base.remoteSidecar, base.baseSidecar, _, rfl, Or.inr rfl⟩

theorem preflight_stop (s : State) (f y : Bool) (r : PushOut)
    (h : preflight s f y = .stop r) :
    r.remote = s.remote ∧ (∀ e ∈ r.effects, e.isWrite = false) ∧ r.uploadedSecret = false ∧
      r.hasId = s.doc.hasId ∧ r.outcome ≠ .pushed ∧ r.outcome ≠ .interrupted := by
  unfold preflight at h
  dsimp only at h
  repeat' split at h
  all_goals (cases h)
  all_goals first
    | (simp [refuse, Effect.isWrite]; done)
    | (obtain ⟨_, _, _, o, he, ho⟩ := conflictOut_eq s (view s).saved (view s).body (view s).ct (refuse s .conflict [.getEntity])
       rw [he]; rcases ho with rfl | rfl <;> simp [refuse, Effect.isWrite])
    | (obtain ⟨_, _, _, o, he, ho⟩ := conflictOut_eq s (view s).saved (view s).body (view s).ct (refuse s .conflict [])
       rw [he]; rcases ho with rfl | rfl <;> simp [refuse, Effect.isWrite])

theorem push_of_stop {s : State} {f y : Bool} {r : PushOut} (x : Fault)
    (h : preflight s f y = .stop r) : push s f y x = r := by
  simp [push, h]

theorem push_of_go {s : State} {f y : Bool} {v : View} {t : Nat} {a : Bool} (x : Fault)
    (h : preflight s f y = .go v t a) : push s f y x = proceed s v t a x := by
  simp [push, h]

theorem preflight_go (s : State) (f y : Bool) (v : View) (t : Nat) (a : Bool)
    (h : preflight s f y = .go v t a) :
    v = view s ∧ (view s).locked = false ∧
      resolveEffectiveCT s.doc.format s.doc.hasId (view s).ct (view s).saved = .ok t ∧
      (s.doc.hasId = true ∨ s.pathTracked = false) ∧ (f = true ∨ s.doc.body ≠ "") := by
  unfold preflight at h
  dsimp only at h
  repeat' split at h
  all_goals (cases h)
  all_goals (refine ⟨rfl, ?_⟩; simp_all; constructor <;> (cases f <;> cases hh : s.doc.hasId <;> simp_all))

/-- Locked Entities are never written, even with `--force`, `--yes`, or any fault. -/
theorem no_write_to_locked (s : State) (f y : Bool) (x : Fault)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true) (hl : s.remote.locked = true) :
    (∀ e ∈ (step s (.push f y x)).effects, e.isWrite = false) ∧
      (step s (.push f y x)).state.remote = s.remote ∧
      (step s (.push f y x)).outcome ≠ .pushed := by
  have hpre : ∃ r, preflight s f y = .stop r := by
    unfold preflight
    simp only [view, hid, hp, hl, Bool.not_true, Bool.false_and, ite_true]
    split <;> simp
  obtain ⟨r, hr⟩ := hpre
  obtain ⟨h1, h2, -, -, h5, -⟩ := preflight_stop s f y r hr
  simp only [step_push, applyPush, push_of_stop x hr]
  exact ⟨h2, h1, h5⟩

/-- A Document without `id` at a tracked path is refused before any API call. -/
theorem tracked_path_without_id_refused (s : State) (f y : Bool) (x : Fault)
    (ht : s.pathTracked = true) (hn : s.doc.hasId = false) :
    (step s (.push f y x)).effects = [] ∧ (step s (.push f y x)).state = s ∧
      ((f = true ∨ s.doc.body ≠ "") → (step s (.push f y x)).outcome = .refusedTrackedPath) := by
  have hr : ∃ o, preflight s f y = .stop (refuse s o []) ∧ ((f = true ∨ s.doc.body ≠ "") → o = .refusedTrackedPath) := by
    unfold preflight
    simp only [ht, hn, Bool.not_false, Bool.true_and, ite_true]
    by_cases he : (!f && s.doc.body == "") = true
    · refine ⟨.refusedEmptyBody, by simp [he], fun h => ?_⟩
      cases f <;> simp_all
    · exact ⟨.refusedTrackedPath, by simp [he], fun _ => rfl⟩
  obtain ⟨o, hp, ho⟩ := hr
  simp only [step_push, push_of_stop x hp, applyPush_refuse]
  exact ⟨trivial, trivial, ho⟩

theorem view_remote (s : State) (hid : s.doc.hasId = true) (hp : s.remote.present = true) :
    view s = { hasRemote := true, body := s.remote.body, ct := if s.remote.isHtml then 1 else 2,
               locked := s.remote.locked, metaRev := s.remote.metaRev, saved := s.saved } := by
  simp [view, hid, hp]

theorem refused_of_stop (s : State) (f y : Bool) (x : Fault) (r : PushOut)
    (h : preflight s f y = .stop r) :
    (∀ e ∈ (step s (.push f y x)).effects, e.isWrite = false) ∧
      (step s (.push f y x)).state.remote = s.remote ∧ (step s (.push f y x)).outcome ≠ .pushed := by
  obtain ⟨h1, h2, -, -, h5, -⟩ := preflight_stop s f y r h
  simp only [step_push, applyPush, push_of_stop x h]
  exact ⟨h2, h1, h5⟩

/-- A divergent remote body (matching neither `saved.remoteBase` nor our own attempted
`saved.pendingBody`) is never overwritten without `--force`. -/
theorem no_overwrite_divergent_remote_without_force (s : State) (y : Bool) (x : Fault)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true)
    (hbase : s.saved.hasBase = true)
    (hdiv : remoteMatchesBase s.remote.body s.saved.remoteBase
      (if s.remote.isHtml then 1 else 2) (savedBaseCT s.saved.contentType) = false)
    (hnp : ∀ pb, s.saved.pendingBody = some pb →
      remoteMatchesBase s.remote.body pb (if s.remote.isHtml then 1 else 2) (pendingBodyCTOf s.saved) = false) :
    (∀ e ∈ (step s (.push false y x)).effects, e.isWrite = false) ∧
      (step s (.push false y x)).state.remote = s.remote ∧
      (step s (.push false y x)).outcome ≠ .pushed := by
  have hres : canResumePendingCreate (view s) s.saved = false := by
    unfold canResumePendingCreate
    rw [view_remote s hid hp]
    dsimp only
    cases hpb : s.saved.pendingBody with
    | none => rfl
    | some pb => simp [hnp pb hpb]
  have hpre : ∃ r, preflight s false y = .stop r := by
    unfold preflight
    dsimp only
    rw [view_remote s hid hp]
    rw [view_remote s hid hp] at hres
    simp only [hid, hbase, hdiv, hres, Bool.not_false, Bool.true_and, Bool.and_false, ite_true]
    repeat' split <;> simp_all
  obtain ⟨r, hr⟩ := hpre
  exact refused_of_stop s false y x r hr

theorem canonHtml_ne_empty {b : String} (h : b ≠ "") : canonHtml b ≠ "" := by
  unfold canonHtml
  split <;> simp_all

/-- A deleted remote body with a non-empty base (and no matching pendingBody) is never treated
as a fresh Entity without `--force`. -/
theorem deleted_remote_not_treated_as_new (s : State) (y : Bool) (x : Fault)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true)
    (hb : s.remote.body = "") (hbase : s.saved.hasBase = true)
    (hrb : s.saved.remoteBase ≠ "")
    (hnp : s.saved.pendingCreate = false) :
    (∀ e ∈ (step s (.push false y x)).effects, e.isWrite = false) ∧
      (step s (.push false y x)).state.remote = s.remote ∧
      (step s (.push false y x)).outcome ≠ .pushed := by
  have hdiv : remoteMatchesBase s.remote.body s.saved.remoteBase
      (if s.remote.isHtml then 1 else 2) (savedBaseCT s.saved.contentType) = false := by
    have hne : canonHtml s.saved.remoteBase ≠ "" := canonHtml_ne_empty hrb
    have h0 : canonHtml "" = "" := rfl
    unfold remoteMatchesBase equivHtml
    rw [hb, h0]
    cases s.remote.isHtml <;> split <;> simp [hne.symm, hrb.symm]
  have hres : canResumePendingCreate (view s) s.saved = false := by
    unfold canResumePendingCreate
    cases s.saved.pendingBody <;> simp [hnp]
  have hpre : ∃ r, preflight s false y = .stop r := by
    unfold preflight
    dsimp only
    rw [view_remote s hid hp]
    rw [view_remote s hid hp] at hres
    simp only [hid, hbase, hdiv, hres, Bool.not_false, Bool.true_and, Bool.and_false, ite_true]
    repeat' split <;> simp_all
  obtain ⟨r, hr⟩ := hpre
  exact refused_of_stop s false y x r hr

/-- With omitted `format:`, an external mode flip between saved base and remote is refused. -/
theorem mode_mismatch_refused_when_format_omitted (s : State) (f y : Bool) (x : Fault)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true)
    (hfmt : s.doc.format = .omitted) (hbase : s.saved.hasBase = true)
    (hmis : savedBaseCT s.saved.contentType ≠ if s.remote.isHtml then 1 else 2) :
    (∀ e ∈ (step s (.push f y x)).effects, e.isWrite = false) ∧
      (step s (.push f y x)).state.remote = s.remote ∧
      (step s (.push f y x)).outcome ≠ .pushed := by
  have hpre : ∃ r, preflight s f y = .stop r := by
    unfold preflight
    rw [view_remote s hid hp]
    unfold resolveEffectiveCT
    simp only [hid, hfmt, hbase]
    repeat' split <;> simp_all
  obtain ⟨r, hr⟩ := hpre
  exact refused_of_stop s f y x r hr

/-- `pull` always refuses when the saved base mode differs from the remote mode, even with explicit `format:`. -/
theorem pull_refuses_mode_mismatch (s : State)
    (hid : s.doc.hasId = true) (hp : s.remote.present = true)
    (hbase : s.saved.hasBase = true)
    (hmis : savedBaseCT s.saved.contentType ≠ if s.remote.isHtml then 1 else 2) :
    (step s .pull).outcome = .refusedModeMismatch ∧ (step s .pull).state = s := by
  simp only [step, pull, hid, Bool.not_true, Bool.false_eq_true, ite_false]
  rw [view_remote s hid hp]
  cases hres : resolveEffectiveCT s.doc.format true (if s.remote.isHtml then 1 else 2) s.saved with
  | mismatch => simp
  | ok t => simp [hbase, hmis]

theorem regetStop_of_race (s : State) (v : View) (k : Ctx) (b : String) (h l : Bool)
    (hreget : k.reget = true)
    (hrace : l = true ∨ (if h then 1 else 2) ≠ k.ct0 ∨ b ≠ k.body0) :
    ∃ r, regetStop s v k (.concurrentEdit b h l) = some r ∧
      r.effects = (midOut s k (.concurrentEdit b h l)).effects := by
  have hb_eq : (latestOf k (.concurrentEdit b h l)).body = b := by simp [latestOf, hreget]
  have hh_eq : (latestOf k (.concurrentEdit b h l)).isHtml = h := by simp [latestOf, hreget]
  have hl_eq : (latestOf k (.concurrentEdit b h l)).locked = l := by simp [latestOf, hreget]
  unfold regetStop
  dsimp only
  rw [hreget, hb_eq, hh_eq, hl_eq]
  simp only [Bool.not_true, Bool.false_eq_true, ite_false]
  repeat' split
  all_goals first
    | exact ⟨_, rfl, rfl⟩
    | (obtain ⟨_, _, _, _, he, -⟩ := conflictOut_eq s v.saved b _ (midOut s k (.concurrentEdit b h l))
       exact ⟨_, rfl, by rw [he]⟩)
    | (rcases hrace with rfl | hct | hb <;> simp_all)

/-- A mid-push concurrent edit, mode flip, or lock observed by the pre-`PATCH` re-GET prevents
`patchEntity` even when `--force` is set. -/
theorem pre_patch_reget_blocks_concurrent_edit (s : State) (v : View) (t : Nat) (a : Bool)
    (b : String) (h l : Bool) (hchg : (mkCtx s v t a).unchanged = false)
    (hrace : l = true ∨ (if h then 1 else 2) ≠ (mkCtx s v t a).ct0 ∨ b ≠ (mkCtx s v t a).body0) :
    ∀ ct body, Effect.patchEntity ct body ∉ (proceed s v t a (.concurrentEdit b h l)).effects := by
  intro ct body
  unfold proceed
  dsimp only
  have hreget : (mkCtx s v t a).reget = true := by
    change !(mkCtx s v t a).unchanged = true
    rw [hchg]
    rfl
  obtain ⟨r, hr, heff⟩ := regetStop_of_race s v (mkCtx s v t a) b h l hreget hrace
  rw [hr, heff]
  have hpre : Effect.patchEntity ct body ∉ (mkCtx s v t a).pre := by
    change Effect.patchEntity ct body ∉ (if !s.doc.hasId then [Effect.createEntity t] else [Effect.getEntity])
    split <;> simp
  have hups : Effect.patchEntity ct body ∉ (mkCtx s v t a).ups := by
    simp only [Ctx.ups, uploadEffects]
    split <;> split <;> simp
  have hreg : Effect.patchEntity ct body ∉ (mkCtx s v t a).regetEffs := by
    simp [Ctx.regetEffs, hreget]
  simp [midOut, hpre, hups, hreg]

/-! ## Sidecars, uploads, and reachable-state invariant -/

def Keeps (old new : Option Sidecar) : Prop := ∀ c, old = some c → new = some c

theorem keeps_refl (o : Option Sidecar) : Keeps o o := fun _ h => h

theorem keeps_ok (old : Option Sidecar) (new : Sidecar) (h : sidecarOk old new = true) :
    Keeps old (some new) := by
  intro c hc
  subst hc
  simp [sidecarOk] at h
  rw [h]

structure Shape (s : State) (k : Ctx) (r : PushOut) : Prop where
  effects : ∀ e ∈ r.effects, e ∈ k.pre ∨ e ∈ k.ups ∨ e = .getEntity ∨ ∃ ct b, e = .patchEntity ct b
  uploaded : r.uploadedSecret = true → k.secretNew = true
  secret : r.remote.secret = (k.r0.secret || r.uploadedSecret)
  hasId : r.hasId = true
  present : r.remote.present = k.r0.present
  rsc : Keeps s.remoteSidecar r.remoteSidecar
  bsc : Keeps s.baseSidecar r.baseSidecar
  fig : k.r0.fig = true → r.remote.fig = true

theorem shape_mid (s : State) (k : Ctx) (x : Fault) : Shape s k (midOut s k x) where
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
  fig h := by unfold midOut latestOf; split <;> (try split) <;> simp [h]

theorem shape_outcome {s : State} {k : Ctx} {r : PushOut} (o : Outcome)
    (h : Shape s k r) : Shape s k { r with outcome := o } :=
  ⟨h.effects, h.uploaded, h.secret, h.hasId, h.present, h.rsc, h.bsc, h.fig⟩

theorem shape_conflictOut {s : State} {k : Ctx} {r : PushOut} (sv : Saved) (b : String) (ct : Nat)
    (h : Shape s k r) :
    Shape s k (conflictOut s sv b ct r) := by
  unfold conflictOut
  split
  · next sv' rs bs heq =>
    unfold raiseConflict at heq
    dsimp only at heq
    split at heq
    · next hok =>
      cases heq
      simp only [Bool.and_eq_true] at hok
      exact ⟨h.effects, h.uploaded, h.secret, h.hasId, h.present, keeps_ok _ _ hok.1, keeps_ok _ _ hok.2, h.fig⟩
    · cases heq
  · exact shape_outcome _ h

theorem shape_regetStop (s : State) (v : View) (k : Ctx)
    (x : Fault) (r : PushOut) (h : regetStop s v k x = some r) : Shape s k r := by
  have hm := shape_mid s k x
  unfold regetStop at h
  dsimp only at h
  repeat' split at h
  all_goals (cases h)
  all_goals first
    | exact shape_outcome _ hm
    | exact shape_conflictOut _ _ _ hm

theorem shape_like_mid {s : State} {k : Ctx} {x : Fault} (r : PushOut)
    (hm : Shape s k (midOut s k x))
    (he : r.effects = (midOut s k x).effects ∨ ∃ ct b, r.effects = (midOut s k x).effects ++ [.patchEntity ct b])
    (hu : r.uploadedSecret = (midOut s k x).uploadedSecret)
    (hs : r.remote.secret = (midOut s k x).remote.secret)
    (hf : r.remote.fig = (midOut s k x).remote.fig)
    (hp : r.remote.present = (midOut s k x).remote.present) (hi : r.hasId = true)
    (hr : r.remoteSidecar = s.remoteSidecar) (hb : r.baseSidecar = s.baseSidecar) : Shape s k r where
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
  fig h := by rw [hf]; exact hm.fig h

theorem shape_finish (s : State) (v : View) (t : Nat) (k : Ctx) (x : Fault) :
    Shape s k (finishPush s v t k x) := by
  have hm := shape_mid s k x
  unfold finishPush
  dsimp only
  split
  all_goals (try split)
  all_goals refine shape_like_mid _ hm ?_ rfl rfl rfl rfl rfl rfl rfl
  all_goals first
    | exact Or.inr ⟨_, _, rfl⟩
    | exact Or.inl (List.append_nil _)

theorem shape_proceed (s : State) (v : View) (t : Nat) (a : Bool) (x : Fault) :
    Shape s (mkCtx s v t a) (proceed s v t a x) := by
  unfold proceed
  dsimp only
  split
  · next u _ hu =>
    refine ⟨?_, (fun h => nomatch h), by simp, rfl, rfl, keeps_refl _, keeps_refl _, id⟩
    intro e he
    simp only [List.mem_append, List.mem_singleton] at he
    rcases he with h | rfl
    · exact Or.inl h
    · exact Or.inr (Or.inl (by rw [hu]; simp))
  · split
    · next r hr => exact shape_regetStop s v _ _ r hr
    · exact shape_finish s v t _ _

theorem conflictOut_keeps (s : State) (sv : Saved) (b : String) (ct : Nat) (base : PushOut)
    (hr : base.remoteSidecar = s.remoteSidecar) (hb : base.baseSidecar = s.baseSidecar) :
    Keeps s.remoteSidecar (conflictOut s sv b ct base).remoteSidecar ∧
      Keeps s.baseSidecar (conflictOut s sv b ct base).baseSidecar := by
  unfold conflictOut
  split
  · next sv' rs bs heq =>
    unfold raiseConflict at heq
    dsimp only at heq
    split at heq
    · next hok =>
      cases heq
      simp only [Bool.and_eq_true] at hok
      exact ⟨keeps_ok _ _ hok.1, keeps_ok _ _ hok.2⟩
    · cases heq
  · simp only [hr, hb]
    exact ⟨keeps_refl _, keeps_refl _⟩

theorem preflight_stop_sidecars (s : State) (f y : Bool) (r : PushOut)
    (h : preflight s f y = .stop r) :
    Keeps s.remoteSidecar r.remoteSidecar ∧ Keeps s.baseSidecar r.baseSidecar := by
  unfold preflight at h
  dsimp only at h
  repeat' split at h
  all_goals (cases h)
  all_goals first
    | exact ⟨keeps_refl _, keeps_refl _⟩
    | exact conflictOut_keeps s (view s).saved (view s).body (view s).ct (refuse s .conflict _) rfl rfl

structure PushFacts (s : State) (r : PushOut) : Prop where
  secretOk : (Effect.uploadSecret ∈ r.effects ∨ r.uploadedSecret = true) → secretApproved s (view s) = true
  rsc : Keeps s.remoteSidecar r.remoteSidecar
  bsc : Keeps s.baseSidecar r.baseSidecar
  keepSecret : s.doc.hasId = true → s.remote.secret = true → r.remote.secret = true
  keepFig : s.doc.hasId = true → s.remote.fig = true → r.remote.fig = true
  secretFrom : r.remote.secret = true → s.remote.secret = true ∨ r.uploadedSecret = true
  present : r.hasId = true → (s.doc.hasId = true → s.remote.present = true) → r.remote.present = true

theorem push_facts (s : State) (f y : Bool) (x : Fault) :
    PushFacts s (push s f y x) := by
  cases hpre : preflight s f y with
  | stop r =>
    rw [push_of_stop x hpre]
    obtain ⟨h1, h2, h3, h4, -⟩ := preflight_stop s f y r hpre
    obtain ⟨k1, k2⟩ := preflight_stop_sidecars s f y r hpre
    refine ⟨?_, k1, k2, fun _ h => h1 ▸ h, fun _ h => h1 ▸ h, fun h => Or.inl (h1 ▸ h), ?_⟩
    · rintro (h | h)
      · have := h2 _ h; simp [Effect.isWrite] at this
      · simp [h3] at h
    · intro hi hp
      rw [h1]; exact hp (h4 ▸ hi)
  | go v t a =>
    rw [push_of_go x hpre]
    obtain ⟨rfl, -⟩ := preflight_go s f y v t a hpre
    have sh := shape_proceed s (view s) t a x
    have hpre' : Effect.uploadSecret ∉ (mkCtx s (view s) t a).pre := by
      simp only [mkCtx]; split <;> simp
    have hups : Effect.uploadSecret ∈ (mkCtx s (view s) t a).ups → (mkCtx s (view s) t a).secretNew = true := by
      simp only [Ctx.ups, uploadEffects]; split <;> split <;> simp_all
    have hsn : (mkCtx s (view s) t a).secretNew = true → secretApproved s (view s) = true := by
      simp only [mkCtx, Bool.and_eq_true]; exact fun h => h.1
    refine ⟨?_, sh.rsc, sh.bsc, ?_, fun hi hf => sh.fig (by simp [mkCtx, hi, hf]), ?_, ?_⟩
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
      cases hu : (proceed s (view s) t a x).uploadedSecret
      · rw [hu] at h; cases hi : s.doc.hasId <;> simp_all [mkCtx]
      · exact Or.inr rfl
    · intro _ hp
      rw [sh.present]; cases hi : s.doc.hasId <;> simp_all [mkCtx]

/-- `push` never mutates the local body, format, `listed`, or category. -/
theorem push_preserves_local_body (s : State) (f y : Bool) (x : Fault) :
    (step s (.push f y x)).state.doc.body = s.doc.body ∧
      (step s (.push f y x)).state.doc.format = s.doc.format ∧
      (step s (.push f y x)).state.doc.listed = s.doc.listed ∧
      (step s (.push f y x)).state.doc.metaRev = s.doc.metaRev :=
  ⟨rfl, rfl, rfl, rfl⟩

/-- A remote-linked `secret.csv` (from remote HTML or Markdown) that is not listed under
`attachments:` is never uploaded by any event under any fault. -/
theorem no_unauthorized_remote_linked_upload (s : State) (ev : Event)
    (hl : isSecretRemoteLinked s = true) (hn : s.doc.listed = false) :
    Effect.uploadSecret ∉ (step s ev).effects ∧ (step s ev).state.secretUploaded = s.secretUploaded := by
  have ha : secretApproved s (view s) = false := by
    unfold isSecretRemoteLinked at hl
    simp [secretApproved, hn, hl]
  cases ev with
  | push f y x =>
    have pf := push_facts s f y x
    simp only [step_push, applyPush]
    refine ⟨fun h => ?_, ?_⟩
    · simp [pf.secretOk (Or.inl h)] at ha
    · cases hu : (push s f y x).uploadedSecret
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

/-- No event ever removes an Attachment from the Entity a Document is bound to. -/
theorem attachments_never_deleted (s : State) (ev : Event) (hid : s.doc.hasId = true) :
    (s.remote.secret = true → (step s ev).state.remote.secret = true) ∧
      (s.remote.fig = true → (step s ev).state.remote.fig = true) := by
  cases ev with
  | push f y x => exact ⟨(push_facts s f y x).keepSecret hid, (push_facts s f y x).keepFig hid⟩
  | pull =>
    constructor <;> intro h <;> simp only [step, pull] <;> repeat' split
    all_goals simp [h]
  | mergeResolved =>
    constructor <;> intro h <;> simp only [step, merge] <;> repeat' split
    all_goals simp [h]
  | _ =>
    constructor <;> intro h <;> simp only [step, webUpdate, ok, skip] <;> repeat' split
    all_goals simp [h]

theorem raiseConflict_some {s : State} {sv sv' : Saved} {b : String} {ct : Nat} {rs bs : Sidecar}
    (h : raiseConflict s sv b ct = some (sv', rs, bs)) :
    Keeps s.remoteSidecar (some rs) ∧ Keeps s.baseSidecar (some bs) ∧ sv'.pendingRemote = some b := by
  unfold raiseConflict at h
  dsimp only at h
  split at h
  · next hok =>
    cases h
    simp only [Bool.and_eq_true] at hok
    exact ⟨keeps_ok _ _ hok.1, keeps_ok _ _ hok.2, rfl⟩
  · cases h

/-- An existing sidecar is never overwritten with different content. -/
theorem no_sidecar_clobber (s : State) (ev : Event)
    (hm : ev ≠ .mergeResolved) (hw : ev ≠ .switchMachine) :
    Keeps s.remoteSidecar (step s ev).state.remoteSidecar ∧ Keeps s.baseSidecar (step s ev).state.baseSidecar := by
  cases ev with
  | push f y x => exact ⟨(push_facts s f y x).rsc, (push_facts s f y x).bsc⟩
  | pull =>
    simp only [step, pull]
    repeat' split
    all_goals first
      | exact ⟨keeps_refl _, keeps_refl _⟩
      | (have := raiseConflict_some ‹_›; exact ⟨this.1, this.2.1⟩)
      | (exact ⟨keeps_ok _ _ (by assumption), keeps_refl _⟩)
  | mergeResolved => exact absurd rfl hm
  | switchMachine => exact absurd rfl hw
  | _ =>
    simp only [step, webUpdate, ok, skip]
    repeat' split
    all_goals exact ⟨keeps_refl _, keeps_refl _⟩

/-- Holds in every reachable state: a Document with an `id` names an existing Entity, and an
Attachment on the remote was uploaded by an approved push. -/
def Inv (s : State) : Prop :=
  (s.doc.hasId = true → s.remote.present = true) ∧ (s.remote.secret = true → s.secretUploaded = true)

theorem inv_init : Inv State.init := by simp [Inv, State.init]

theorem inv_step (s : State) (ev : Event) (h : Inv s) : Inv (step s ev).state := by
  obtain ⟨h1, h2⟩ := h
  cases ev with
  | push f y x =>
    have pf := push_facts s f y x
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

end Elport
