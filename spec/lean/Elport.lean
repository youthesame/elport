import Lean
import Elport.Kernel
import Elport.Theorems
import Elport.Scenarios
import Oracle

open Lean in
#eval show CoreM Unit from do
  let env ← getEnv
  let mods := env.header.moduleNames
  let rootDir := ((← read).fileName : System.FilePath).parent.getD "."
  let base := (rootDir.toString.replace "\\" "/").trimAsciiEnd.toString.dropSuffix "/" |>.toString
  let prefixStr := if base == "" || base == "." then "" else base ++ "/"
  let mut localMods : List Name := [env.mainModule]
  for path in (← System.FilePath.walkDir rootDir (fun p => pure (p.fileName != some ".lake"))) do
    if path.extension == some "lean" then
      let norm := (path.toString.replace "\\" "/").dropPrefix "./" |>.toString
      let rel := (norm.dropPrefix prefixStr).toString
      let stem := (rel.dropSuffix ".lean").toString
      let modName := (stem.splitOn "/").foldl Name.str .anonymous
      if modName != env.mainModule && !mods.contains modName then
        throwError "unimported Lean module {modName} ({rel}); import it in Elport.lean so its axioms are audited"
      localMods := modName :: localMods
  let allowed : List Name := [`propext, `Classical.choice, `Quot.sound]
  for (name, info) in env.constants.map₁.toList ++ env.constants.map₂.toList do
    let modName : Name := match env.getModuleIdxFor? name with
      | some idx => mods[idx.toNat]?.getD .anonymous
      | none => env.mainModule
    if localMods.contains modName then
      if info.isAxiom then
        throwError "forbidden user axiom {name} in {modName}"
      for ax in (← collectAxioms name) do
        if !allowed.contains ax then
          throwError "{name} in {modName} depends on disallowed axiom {ax}"
