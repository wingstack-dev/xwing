package main

import (
	"encoding/json"
	"fmt"
	"os"
)

func cmdCompletion(args []string) error {
	var shell, output string
	rest, err := extractFlags(args, map[string]*string{"shell": &shell, "o": &output}, nil)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("select completion shell with --shell")
	}
	switch shell {
	case "zsh":
		return printShellArtifact("completion", zshCompletion, output)
	case "bash":
		return printShellArtifact("completion", bashCompletion, output)
	default:
		return fmt.Errorf("completion needs --shell zsh or --shell bash")
	}
}

func printShellArtifact(kind, text, output string) error {
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": kind, "text": text})
	}
	_, err := fmt.Fprint(os.Stdout, text)
	return err
}

const zshCompletion = `#compdef xwing
_xwing() {
 local -a commands
 commands=(
  'serve:Local environment dashboard'
  'app:Application commands and managed runs'
  'env:Environment lifecycle and navigation'
  'switch:Jump to an environment, or pick one'
  'tool:Private candidate tools'
  'config:Settings profiles and shell integration'
  'init:Prepare local state'
  'info:Inspect installation'
  'docs:Read documentation'
  'version:Report build'
  'update:Update Xwing'
  'help:Show help'
 )
 if (( CURRENT == 2 )); then _describe 'command' commands; return; fi
 local group="$words[2]" sub="$words[3]"
 if (( CURRENT == 3 )); then
  case "$group" in
   serve) compadd start stop restart status logs run ;;
   app) compadd install build test run commands list show logs stop ;;
   env) compadd set adopt show current rename open repair attach copy edit archive close delete restore land publish links handoff evidence scratch hold pin unpin bundle branch activity health doctor context create add list find status refresh enter exec policy migrate gc prune remove reclaim maintain ;;
   tool) compadd install list pin resolve run remove gc ;;
   config) compadd show edit env profile shell-init completion ;;
  esac
  [[ "$group" == serve || "$group" == app || "$group" == env || "$group" == tool || "$group" == config ]] && return
 fi
 case "$group:$sub" in
  info:*) compadd -- --for-agent -o --output ;;
  switch:*) compadd -- --repo --all -o --output ;;
  docs:*) compadd -- --web -o --output ;;
  config:profile) if (( CURRENT == 4 )); then compadd list show create edit; else compadd -- --name --from-current -o --output; fi ;;
  config:env) if (( CURRENT == 4 )); then compadd init list inspect link adopt exec shell audit; else compadd -- --path --profile --profiles --repo --dry-run --force --file -o --output; fi ;;
  config:shell-init|config:completion) _arguments '--shell[shell]:shell:(zsh bash)' '-o[output]:format:(pretty json plain)' '--output[output]:format:(pretty json plain)' ;;
  env:exec) compadd -- --session --repo --install --scratch ;;
  env:branch) if (( CURRENT == 4 )); then compadd rename; else compadd -- --session --name --repo -o --output; fi ;;
  env:handoff) if (( CURRENT == 4 )); then compadd path attach create list show accept reject supersede; else compadd -- --session --id --file -o --output; fi ;;
  env:evidence) if (( CURRENT == 4 )); then compadd path; else compadd -- --session --project --work -o --output; fi ;;
  env:scratch) if (( CURRENT == 4 )); then compadd path; else compadd -- --session -o --output; fi ;;
  env:hold) if (( CURRENT == 4 )); then compadd register release list; else compadd -- --session --owner --key --label --detail -o --output; fi ;;
  env:pin) compadd -- --session --reason -o --output ;;
  env:unpin) compadd -- --session -o --output ;;
  env:bundle)
   if (( CURRENT == 4 )); then
    compadd create add drop status
   else
    case "$words[4]" in
     create) compadd -- --name --repo --from --base --branch --install -o --output ;;
     add) compadd -- --session --from -o --output ;;
     drop) compadd -- --session --member -o --output ;;
     status) compadd -- --session -o --output ;;
     *) compadd -- --session --name --repo --from --base --branch --member --install -o --output ;;
    esac
   fi ;;
  serve:*) compadd -- --addr --limit --follow -o --output ;;
  app:*) compadd -- --path --session --repo --profile --name --command --dry-run --detach --all --run --since --stream --level --search --limit --follow -o --output ;;
  env:*) compadd -- --session --repo --name --branch --base --slug --title --body-file --delivery --ticket --description --profile --current --new --join --offline --all --apply --force --dry-run --run-hooks --path --id --pin --install --takeover --copy --jump --pr --keep-branch --freshness --published --sessions -o --output ;;
  tool:*) compadd -- --session --repo --tool --env --rev --no-promote --grace --dry-run --apply --force -o --output ;;
 esac
}
compdef _xwing xwing
`

const bashCompletion = `_xwing_completions() {
 local cur="${COMP_WORDS[COMP_CWORD]}" group="${COMP_WORDS[1]}" sub="${COMP_WORDS[2]}"
 if [[ $COMP_CWORD -eq 1 ]]; then COMPREPLY=( $(compgen -W "serve app env switch tool config init info docs version update help" -- "$cur") ); return; fi
 if [[ $COMP_CWORD -eq 2 ]]; then
  case "$group" in
   serve) COMPREPLY=( $(compgen -W "start stop restart status logs run" -- "$cur") ) ;;
   app) COMPREPLY=( $(compgen -W "install build test run commands list show logs stop" -- "$cur") ) ;;
   env) COMPREPLY=( $(compgen -W "set adopt show current rename open repair attach copy edit archive close delete restore land publish links handoff evidence scratch hold pin unpin bundle branch activity health doctor context create add list find status refresh enter exec policy migrate gc prune remove reclaim maintain" -- "$cur") ) ;;
   tool) COMPREPLY=( $(compgen -W "install list pin resolve run remove gc" -- "$cur") ) ;;
   config) COMPREPLY=( $(compgen -W "show edit env profile shell-init completion" -- "$cur") ) ;;
  esac
  [[ "$group" == serve || "$group" == app || "$group" == env || "$group" == tool || "$group" == config ]] && return
 fi
 case "$group:$sub" in
  info:*) COMPREPLY=( $(compgen -W "--for-agent -o --output" -- "$cur") ) ;;
  switch:*) COMPREPLY=( $(compgen -W "--repo --all -o --output" -- "$cur") ) ;;
  docs:*) COMPREPLY=( $(compgen -W "--web -o --output" -- "$cur") ) ;;
  config:profile) COMPREPLY=( $(compgen -W "list show create edit --name --from-current -o --output" -- "$cur") ) ;;
  config:env) COMPREPLY=( $(compgen -W "init list inspect link adopt exec shell audit --path --profile --profiles --repo --dry-run --force --file -o --output" -- "$cur") ) ;;
  config:shell-init|config:completion) COMPREPLY=( $(compgen -W "--shell zsh bash -o --output plain json pretty" -- "$cur") ) ;;
  env:exec) COMPREPLY=( $(compgen -W "--session --repo --install --scratch" -- "$cur") ) ;;
  env:branch) COMPREPLY=( $(compgen -W "rename --session --name --repo -o --output" -- "$cur") ) ;;
  env:handoff) COMPREPLY=( $(compgen -W "path attach create list show accept reject supersede --session --id --file -o --output" -- "$cur") ) ;;
  env:evidence) COMPREPLY=( $(compgen -W "path --session --project --work -o --output" -- "$cur") ) ;;
  env:scratch) COMPREPLY=( $(compgen -W "path --session -o --output" -- "$cur") ) ;;
  env:hold) COMPREPLY=( $(compgen -W "register release list --session --owner --key --label --detail -o --output" -- "$cur") ) ;;
  env:pin) COMPREPLY=( $(compgen -W "--session --reason -o --output" -- "$cur") ) ;;
  env:unpin) COMPREPLY=( $(compgen -W "--session -o --output" -- "$cur") ) ;;
  env:bundle)
   if [[ $COMP_CWORD -eq 3 ]]; then
    COMPREPLY=( $(compgen -W "create add drop status" -- "$cur") )
   else
    case "${COMP_WORDS[3]}" in
     create) COMPREPLY=( $(compgen -W "--name --repo --from --base --branch --install -o --output" -- "$cur") ) ;;
     add) COMPREPLY=( $(compgen -W "--session --from -o --output" -- "$cur") ) ;;
     drop) COMPREPLY=( $(compgen -W "--session --member -o --output" -- "$cur") ) ;;
     status) COMPREPLY=( $(compgen -W "--session -o --output" -- "$cur") ) ;;
     *) COMPREPLY=( $(compgen -W "create add drop status --session --name --repo --from --base --branch --member --install -o --output" -- "$cur") ) ;;
    esac
   fi ;;
  serve:*) COMPREPLY=( $(compgen -W "--addr --limit --follow -o --output" -- "$cur") ) ;;
  app:*) COMPREPLY=( $(compgen -W "--path --session --repo --profile --name --command --dry-run --detach --all --run --since --stream --level --search --limit --follow -o --output" -- "$cur") ) ;;
  env:*) COMPREPLY=( $(compgen -W "--session --repo --name --branch --base --slug --title --body-file --delivery --ticket --description --profile --current --new --join --offline --all --apply --force --dry-run --run-hooks --path --id --pin --install --takeover --copy --jump --pr --keep-branch --freshness --published --sessions -o --output" -- "$cur") ) ;;
  tool:*) COMPREPLY=( $(compgen -W "--session --repo --tool --env --rev --no-promote --grace --dry-run --apply --force -o --output" -- "$cur") ) ;;
 esac
}
complete -F _xwing_completions xwing
`
