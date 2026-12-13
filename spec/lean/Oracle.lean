import Elport.Kernel
import Elport.Scenarios
open Lean Elport

/-!
JSONL oracle for the Go differential tests. Each stdin line `{"state": State, "events": [Event]}`
yields one stdout line `[{"state": State, "outcome": Outcome, "effects": [Effect]}, ...]` with the
result after every event (an `{"error": ...}` line for malformed input).

`oracle scenarios DIR` instead writes every named scenario of `Elport.Scenarios` to
`DIR/<name>.json` as `{"name", "state", "events", "steps"}`; `oracle check-scenarios DIR` exits 1
when a file there is missing, differs from what `scenarios` would write, or has no scenario.
-/

structure Request where
  state : State
  events : List Event
deriving FromJson

def answer (line : String) : Json :=
  match Json.parse line >>= fromJson? (α := Request) with
  | .ok r => toJson (runSteps r.state r.events)
  | .error err => Json.mkObj [("error", err)]

partial def loop (stdin stdout : IO.FS.Stream) : IO Unit := do
  let line ← stdin.getLine
  if line.isEmpty then return
  stdout.putStrLn (answer line).compress
  stdout.flush
  loop stdin stdout

def scenarioFile (sc : Scenario) : String :=
  let j := Json.mkObj [("name", sc.name), ("state", toJson State.init), ("events", toJson sc.events),
    ("steps", toJson (runSteps State.init sc.events))]
  j.pretty 100 ++ "\n"

def writeScenarios (dir : System.FilePath) : IO Unit := do
  IO.FS.createDirAll dir
  for sc in scenarios do
    IO.FS.writeFile (dir / s!"{sc.name}.json") (scenarioFile sc)

def checkScenarios (dir : System.FilePath) : IO UInt32 := do
  let mut bad : Array String := #[]
  for sc in scenarios do
    let path := dir / s!"{sc.name}.json"
    let cur ← if ← path.pathExists then some <$> IO.FS.readFile path else pure none
    if cur.map (·.replace "\r\n" "\n") != some (scenarioFile sc) then
      bad := bad.push s!"{sc.name}.json is missing or stale"
  for e in ← dir.readDir do
    if e.fileName.endsWith ".json" && !scenarios.any (·.name ++ ".json" == e.fileName) then
      bad := bad.push s!"{e.fileName} has no scenario in Elport/Scenarios.lean"
  for b in bad do
    IO.eprintln b
  return if bad.isEmpty then 0 else 1

def main (args : List String) : IO UInt32 := do
  match args with
  | ["scenarios", dir] => writeScenarios dir; return 0
  | ["check-scenarios", dir] => checkScenarios dir
  | [] => loop (← IO.getStdin) (← IO.getStdout); return 0
  | _ => throw (IO.userError "usage: oracle [scenarios DIR | check-scenarios DIR]")
