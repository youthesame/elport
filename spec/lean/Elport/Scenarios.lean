import Elport.Kernel

/-!
# Named scenarios

`lake exe oracle scenarios ../../testdata/lean` writes each scenario (from `State.init`) as
`testdata/lean/<name>.json`; `TestLeanTracesReplayAgainstGoSync` replays them against the real
Go `sync.Push`/`Pull`/`Merge`, and `oracle check-scenarios DIR` fails it when a file is missing,
stale, or has no scenario here.
-/

namespace Elport

structure Scenario where
  name : String
  events : List Event

private def p (force := false) (assumeYes := false) (fault := Fault.none) : Event :=
  .push force assumeYes fault

def scenarios : List Scenario := [
  { name := "traceDefaultHtmlRoundTripAndConflictMerge",
    events := [p, .webEdit "web_html_1", .pull, .localEdit "v2", p,
      .webEdit "web_html_2", .localEdit "v3", p, .mergeResolved, p] },
  { name := "traceCreateResumeConflictMerge",
    events := [p (fault := .responseLost), p (fault := .concurrentEdit "v2|html" true false),
      p, .mergeResolved, .localEdit "v3", p] },
  { name := "traceLockAndModeMismatchRefusal",
    events := [p, .webSetLock true, .localEdit "v2", p true, .webSetLock false,
      .webSetHtml false, .pull, p true, .setFormat .html, p, p true, p (force := true) (assumeYes := true)] },
  { name := "traceRemoteLinkedPathProtection",
    events := [p, .webEdit "bt_html_secret", .pull, .localEdit "link_secret", p,
      .setListed true, p, .setFormat .markdown, .setListed false, p (assumeYes := true),
      .webEdit "link_secret|norm", .pull, .webEdit "v2|norm", p true, .setListed true, p] },
  { name := "traceInterruptedBeforePatchDetectsWebEdit",
    events := [p (fault := .uploadFails), .webEdit "v2|html", p, .mergeResolved, p] },
  { name := "tracePendingCreatePatchFailWebEditConflict",
    events := [p (fault := .patchFails), .webEdit "v2|html", p, .mergeResolved, p] },
  { name := "traceSidecarCollisionRefused",
    events := [p, .webEdit "v2|html", .localEdit "v3", p, .webEdit "v3|html", p, .mergeResolved, p true] },
  { name := "traceSecondMachineNoBaseAdoptionAndConflict",
    events := [p, .switchMachine, .pull, .switchMachine, p,
      .switchMachine, .localEdit "v2", .pull, p, .localEdit "", p,
      .localEdit "v1", .pull, .mergeResolved] },
  { name := "traceExplicitFormatSwitchAndDeletion",
    events := [.setFormat .markdown, p, .stripLegacyContentType, .setFormat .html,
      p, p (assumeYes := true), .webEdit "", p, p true] },
  { name := "traceTrackedPathStrippedIdRefusal",
    events := [p, .stripId, p, p true, .setFormat .markdown, p true,
      .setFormat .omitted, .restoreId, p, .switchMachine, .stripId,
      p (fault := .uploadFails), .stripId, p true, .restoreId, p, .localEdit "v2", p] },
  { name := "tracePrePatchReGetRaces",
    events := [p, .localEdit "v2", p (fault := .concurrentEdit "web_html_1" true false),
      .mergeResolved, p (fault := .concurrentEdit "v2|html" false false),
      p (fault := .concurrentEdit "v2|html" true true), p (fault := .lockAfterPatch)] },
  { name := "traceForcePrePatchRaceRefused",
    events := [.localEdit "web_1", p, .localEdit "web_2",
      p (force := true) (fault := .concurrentEdit "web_html_2" true false)] },
  { name := "traceLossyCommentConflictAndMerge",
    events := [.localEdit "v1|comment", p, .webEdit "v1|html", .pull,
      .webEdit "v2|html", .pull, .mergeResolved, p] },
  { name := "traceModeFlipPullRefusalAndHtmlEquiv",
    events := [p, .webSetHtml false, .setFormat .markdown, .pull,
      .setFormat .html, p (force := true) (assumeYes := true),
      .webEdit "v1|html_raw", p, .webEdit "v1|html", p] },
  { name := "traceSidecarKeyOrderCollision",
    events := [.setFormat .markdown, p, .webEdit "v2|norm", .localEdit "v3", p,
      .setFormat .omitted, .setFormat .markdown, p, .mergeResolved, p] },
  { name := "traceCategoryMatchingRemoteSkipsPatch",
    events := [p (fault := .patchFails), .webEditMeta, .pull, p (fault := .patchFails),
      .webEdit "v2|html", p (fault := .concurrentEdit "" true false), .mergeResolved, .localEdit "", p true] },
  { name := "traceFigAttachedOnlyWhenUploaded",
    events := [.localEdit "", p true, .localEdit "v2", p (fault := .uploadFails), p,
      .switchMachine, .stripId, .localEdit "", p true, .webEdit "v3|html", .pull, .localEdit "v1", p] }
]

def stepsOf (name : String) : List StepOut :=
  match scenarios.find? (·.name == name) with
  | some sc => runSteps State.init sc.events
  | none => []

def outcomesOf (name : String) : List Outcome :=
  (stepsOf name).map (·.outcome)

#guard outcomesOf "traceDefaultHtmlRoundTripAndConflictMerge" ==
  [.pushed, .ok, .pulled, .ok, .pushed, .ok, .ok, .conflict, .resolved, .pushed]
#guard outcomesOf "traceCreateResumeConflictMerge" ==
  [.interrupted, .conflict, .conflict, .resolved, .ok, .pushed]
#guard outcomesOf "traceLockAndModeMismatchRefusal" ==
  [.pushed, .ok, .ok, .refusedLocked, .ok, .ok, .refusedModeMismatch, .refusedModeMismatch, .ok,
   .conflict, .refusedConfirmSwitch, .pushed]
#guard outcomesOf "traceInterruptedBeforePatchDetectsWebEdit" ==
  [.interrupted, .ok, .conflict, .resolved, .pushed]
#guard outcomesOf "tracePendingCreatePatchFailWebEditConflict" ==
  [.interrupted, .ok, .conflict, .resolved, .pushed]
#guard outcomesOf "traceSidecarCollisionRefused" ==
  [.pushed, .ok, .ok, .conflict, .ok, .refusedSidecar, .resolved, .pushed]
#guard outcomesOf "traceSecondMachineNoBaseAdoptionAndConflict" ==
  [.pushed, .ok, .upToDate, .ok, .pushed, .ok, .ok, .noBaseConflict, .refusedNoBase, .ok,
   .refusedEmptyBody, .ok, .upToDate, .refusedNoConflict]
#guard outcomesOf "traceForcePrePatchRaceRefused" ==
  [.ok, .pushed, .ok, .conflict]
#guard outcomesOf "traceLossyCommentConflictAndMerge" ==
  [.ok, .pushed, .ok, .upToDate, .ok, .conflict, .resolved, .pushed]
#guard outcomesOf "traceModeFlipPullRefusalAndHtmlEquiv" ==
  [.pushed, .ok, .ok, .refusedModeMismatch, .ok, .pushed, .ok, .pushed, .ok, .pushed]
#guard outcomesOf "traceSidecarKeyOrderCollision" ==
  [.ok, .pushed, .ok, .ok, .conflict, .ok, .ok, .refusedSidecar, .resolved, .pushed]
#guard outcomesOf "traceCategoryMatchingRemoteSkipsPatch" ==
  [.interrupted, .ok, .upToDate, .interrupted, .ok, .conflict, .resolved, .ok, .pushed]

end Elport
