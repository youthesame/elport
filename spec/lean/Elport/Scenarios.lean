import Elport.Kernel

/-!
# Named scenarios

`lake exe oracle scenarios ../../testdata/lean` writes each scenario (from `State.init`) as
`testdata/lean/<name>.json`; `TestLeanTracesReplayAgainstGoSync` replays them against the real
Go `sync.Push`/`Pull`/`Merge`, and `oracle check-scenarios DIR` fails it when a file is missing,
stale, or has no scenario here. The `#guard`s pin the outcomes each scenario is about.
-/

namespace Elport

structure Scenario where
  name : String
  events : List Event

private def p (force := false) (confirm : Option String := none) (fault := Fault.none) : Event :=
  .push force confirm fault

def scenarios : List Scenario := [
  { name := "traceCreateResumeConflictMerge",
    events := [p (fault := .responseLost), p (fault := .concurrentEdit "v2|norm" false false .owner),
      p, .mergeResolved, .localEdit "v3", p] },
  { name := "traceLockAndHtmlRefusal",
    events := [p, .webSetLock true, .localEdit "v2", p true, .webSetLock false, .webSetHtml true, p true,
      .pull, .webSetHtml false, p] },
  { name := "traceRemoteLinkedPathProtection",
    events := [p, .webEdit "link_secret|norm", .pull, .webEdit "v2|norm", p true, .setListed true, p] },
  { name := "traceInterruptedBeforePatchDetectsWebEdit",
    events := [p (fault := .uploadFails), .webEdit "v2|norm", p, .mergeResolved, p] },
  { name := "traceSidecarCollisionRefused",
    events := [p, .webEdit "v2|norm", .localEdit "v3", p, .webEdit "v3|norm", p, .mergeResolved, p] },
  { name := "traceHtmlNewRepushAndWebConflict",
    events := [.setFormat .html, p, .localEdit "v2", p, .webEdit "web_html_1", p true, p (confirm := "v2|html"),
      p (confirm := "web_html_1"), .localEdit "v3", p (fault := .responseLost), p true,
      p (confirm := "v3|html")] },
  { name := "traceHtmlLegacyMigrateEmptyOmitAndRevert",
    events := [p, .stripLegacyContentType, .setFormat .html, p, .localEdit "", p true, .setFormat .omitted,
      p true, .localEdit "v1", .setFormat .markdown, p, .webEdit "v2|norm", .pull] },
  { name := "traceHtmlPendingPublishRecovery",
    events := [.setFormat .html, p (fault := .responseLost), .setFormat .markdown, p (confirm := "v1|html"),
      .setFormat .html, p (confirm := "v1|html"), .webEdit "bt_html_secret", .setFormat .markdown,
      p (confirm := "bt_html_secret") (fault := .responseLost), .localEdit "link_secret", p true,
      p (confirm := "v1|norm")] },
  { name := "traceHtmlSecondMachineAdoptionAndPrePatchReGet",
    events := [.setFormat .html, p, .switchMachine .collab, p true, p (confirm := "v1|html"),
      .switchMachine .owner, p true,
      p (confirm := "v1|html") (fault := .concurrentEdit "v1|html" true false .collab),
      .webSetOwner .owner, .webEdit "bt_html_secret", .localEdit "v2",
      p (confirm := "bt_html_secret") (fault := .responseLost), .webSetOwner .collab,
      p (confirm := "v2|html"), .webSetOwner .owner, .localEdit "link_secret", p (confirm := "v2|html"),
      .localEdit "v3", p (fault := .concurrentEdit "link_secret|html" false false .owner)] },
  { name := "traceHtmlExternalModeSwitchAndDeletion",
    events := [.setFormat .html, p, .webSetHtml false, .pull, p, .setFormat .markdown,
      p (confirm := "v1|html") (fault := .patchFails), .setFormat .html, .webSetHtml true, .webEdit "", p,
      p (confirm := "")] },
  { name := "traceHtmlMetadataPullAndFormatAwareRemotePath",
    events := [.setFormat .html, p, .webEditMeta, .pull, .webEdit "bt_html_secret", .localEdit "link_secret",
      p (confirm := "bt_html_secret"), .setListed true, p] },
  { name := "traceHtmlPrePatchReGetAndPostReGetRace",
    events := [.setFormat .html, p, .localEdit "v2", p (fault := .concurrentEdit "web_html_1" true false .owner),
      .webSetLock true, p (confirm := "web_html_1"), .webSetLock false, p (confirm := "web_html_1"),
      .localEdit "v3", p (fault := .lockAfterPatch)] },
  { name := "traceTrackedPathStrippedIdRefusal",
    events := [p, .stripId, p, p true, .setFormat .html, p true, p true (fault := .uploadFails),
      .setFormat .omitted, .restoreId, p, .switchMachine .owner, .stripId, .setFormat .html,
      p (fault := .uploadFails), .stripId, p true, .setFormat .markdown, p true, .restoreId,
      .setFormat .html, p, .localEdit "v2", p] },
  { name := "traceRawHtmlRoundTripRepush",
    events := [.localEdit "v2", p, .webEdit "v2|html", .pull, p (fault := .responseLost), p, .mergeResolved, p,
      .setFormat .html, p] },
  { name := "traceHtmlCreateRaceAndSwitchUserRecovery",
    events := [.setFormat .html, p (fault := .concurrentEdit "web_html_1" false false .owner),
      .switchMachine .owner, .stripId, p (fault := .concurrentEdit "" true false .owner),
      .switchMachine .owner, .stripId, p (fault := .concurrentEdit "" false true .owner),
      .switchMachine .owner, .stripId, p (fault := .responseLost),
      .switchUser .collab, p (confirm := "v1|html"), .switchUser .owner, p (confirm := "v1|html")] },
  { name := "traceFigAttachedOnlyWhenUploaded",
    events := [.localEdit "", p true, .localEdit "v2", p (fault := .uploadFails), p,
      .switchMachine .owner, .stripId, .localEdit "", p true, .webEdit "v3|norm", .pull, .localEdit "v1", p] },
  { name := "traceSidecarKeyOrderCollision",
    events := [.setFormat .markdown, p, .webEdit "v2|norm", .localEdit "v3", p, .setFormat .omitted,
      .setFormat .markdown, p, .mergeResolved, p] },
  { name := "traceSecondMachineNoBaseRefusals",
    events := [p, .switchMachine .owner, .localEdit "v2", .pull, p, .localEdit "", p, .localEdit "v1", .pull,
      .pull, .setFormat .html, p (confirm := "v2|norm"), .mergeResolved, p (confirm := "v1|norm")] },
  { name := "traceCategoryMatchingRemoteSkipsPatch",
    events := [p (fault := .patchFails), .webEditMeta, .pull, p (fault := .patchFails), .webEdit "v2|norm",
      p (fault := .concurrentEdit "" false false .owner), .mergeResolved, .localEdit "", p true] },
  { name := "traceHtmlCreatedInHtmlModeRecovery",
    events := [.setCreateHtml true, .setFormat .html, .localEdit "", p true (fault := .responseLost), p true] }
]

def stepsOf (name : String) : List StepOut :=
  match scenarios.find? (·.name == name) with
  | some sc => runSteps State.init sc.events
  | none => []

def outcomesOf (name : String) : List Outcome :=
  (stepsOf name).map (·.outcome)

#guard outcomesOf "traceCreateResumeConflictMerge" ==
  [.interrupted, .conflict, .conflict, .resolved, .ok, .pushed]
#guard outcomesOf "traceLockAndHtmlRefusal" ==
  [.pushed, .ok, .ok, .refusedLocked, .ok, .ok, .refusedHtml, .refusedHtml, .ok, .pushed]
#guard outcomesOf "traceTrackedPathStrippedIdRefusal" ==
  [.pushed, .ok, .refusedTrackedPath, .refusedTrackedPath, .ok, .refusedTrackedPath, .refusedTrackedPath,
   .ok, .ok, .pushed, .ok, .ok, .ok, .interrupted, .ok, .refusedTrackedPath, .ok, .refusedTrackedPath, .ok,
   .ok, .pushed, .ok, .pushed]
#guard outcomesOf "traceRawHtmlRoundTripRepush" ==
  [.ok, .pushed, .ok, .pulled, .interrupted, .conflict, .resolved, .pushed, .ok, .pushed]
#guard outcomesOf "traceHtmlCreateRaceAndSwitchUserRecovery" ==
  [.ok, .conflictHtml, .ok, .ok, .refusedModeMismatch, .ok, .ok, .refusedLocked, .ok, .ok, .interrupted,
   .ok, .refusedPendingPublish, .ok, .pushed]
#guard outcomesOf "traceFigAttachedOnlyWhenUploaded" ==
  [.ok, .pushed, .ok, .interrupted, .pushed, .ok, .ok, .ok, .pushed, .ok, .pulled, .ok, .pushed]
#guard outcomesOf "traceSidecarKeyOrderCollision" ==
  [.ok, .pushed, .ok, .ok, .conflict, .ok, .ok, .refusedSidecar, .resolved, .pushed]

#guard outcomesOf "traceSecondMachineNoBaseRefusals" ==
  [.pushed, .ok, .ok, .noBaseConflict, .refusedNoBase, .ok, .refusedEmptyBody, .ok, .pulled, .upToDate, .ok,
   .refusedConfirmMismatch, .refusedNoConflict, .pushed]
#guard outcomesOf "traceCategoryMatchingRemoteSkipsPatch" ==
  [.interrupted, .ok, .upToDate, .interrupted, .ok, .conflict, .resolved, .ok, .pushed]
#guard (stepsOf "traceCategoryMatchingRemoteSkipsPatch").getLast?.map (·.effects) == some [.getEntity]
#guard outcomesOf "traceHtmlCreatedInHtmlModeRecovery" == [.ok, .ok, .ok, .interrupted, .pushed]
#guard (stepsOf "traceHtmlCreatedInHtmlModeRecovery")[3]?.bind (·.state.saved.pendingPublish.map (·.preCT))
  == some 1

end Elport
