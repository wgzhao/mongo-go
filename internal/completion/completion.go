// Package completion generates outer-shell completion scripts for the mongo-go
// command line interface. Flag candidates are generated from the same flag
// definitions used by --help and argument parsing, so new flags stay in sync.
// REPL-internal completion/highlighting is intentionally not touched.
package completion

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/pflag"

	"github.com/wgzhao/mongo-go/internal/config"
)

// Shells lists the supported outer-shell completion targets.
func Shells() []string {
	return []string{"bash", "zsh", "fish"}
}

// Supported reports whether shell is a supported completion target.
func Supported(shell string) bool {
	for _, s := range Shells() {
		if s == shell {
			return true
		}
	}
	return false
}

type flagInfo struct {
	Name       string
	Short      string
	Bool       bool
	Optional   bool
	File       bool
	Choices    []string
	Usage      string
	IsValue    bool
	IsPassword bool
}

var choicesByFlag = map[string][]string{
	"json":                    {"relaxed", "canonical"},
	"authenticationMechanism": {"SCRAM-SHA-256", "SCRAM-SHA-1", "MONGODB-X509", "PLAIN"},
}

var explicitFileFlags = map[string]bool{
	"tlsCAFile":             true,
	"tlsCertificateKeyFile": true,
	"file":                  true,
	"config":                true,
}

func isFileFlag(f *pflag.Flag) bool {
	if explicitFileFlags[f.Name] {
		return true
	}
	name := strings.ToLower(f.Name)
	usage := strings.ToLower(f.Usage)
	if strings.HasSuffix(name, "profile") || strings.HasSuffix(name, "profiles") {
		return false
	}
	if strings.HasSuffix(name, "file") || strings.HasSuffix(name, "files") ||
		strings.HasSuffix(name, "path") || strings.HasSuffix(name, "-out") ||
		name == "out" || name == "output" {
		return true
	}
	return strings.Contains(usage, "path to") ||
		strings.Contains(usage, "file(s)") ||
		strings.Contains(usage, "file for") ||
		strings.Contains(usage, "file to") ||
		strings.Contains(usage, "output file")
}

func collectFlags() []flagInfo {
	fs := config.FlagSet()
	var flags []flagInfo
	fs.VisitAll(func(f *pflag.Flag) {
		isBool := f.Value.Type() == "bool"
		info := flagInfo{
			Name:       f.Name,
			Short:      f.Shorthand,
			Bool:       isBool,
			Optional:   f.NoOptDefVal != "",
			File:       isFileFlag(f),
			Choices:    choicesByFlag[f.Name],
			Usage:      f.Usage,
			IsValue:    !isBool,
			IsPassword: f.Name == "password",
		}
		flags = append(flags, info)
	})
	return flags
}

func joinNames(flags []flagInfo, filter func(flagInfo) bool) string {
	var names []string
	for _, f := range flags {
		if filter(f) {
			names = append(names, f.Name)
		}
	}
	return strings.Join(names, " ")
}

func allFlagCandidates(flags []flagInfo) []string {
	var out []string
	for _, f := range flags {
		out = append(out, "--"+f.Name)
		if f.Short != "" {
			out = append(out, "-"+f.Short)
		}
	}
	sort.Strings(out)
	return out
}

func shellQuoteList(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, v := range values {
		quoted = append(quoted, "'"+strings.ReplaceAll(v, "'", "'\\''")+"'")
	}
	return strings.Join(quoted, " ")
}

func choicesCases(flags []flagInfo) string {
	var b strings.Builder
	for _, f := range flags {
		if len(f.Choices) == 0 {
			continue
		}
		fmt.Fprintf(&b, "        %s) printf '%%s\\n' %s ;;\n", f.Name, strings.Join(f.Choices, " "))
	}
	return b.String()
}

func choicesCasesZsh(flags []flagInfo) string {
	var b strings.Builder
	for _, f := range flags {
		if len(f.Choices) == 0 {
			continue
		}
		fmt.Fprintf(&b, "        %s) reply=(%s) ;;\n", f.Name, strings.Join(f.Choices, " "))
	}
	return b.String()
}

func choicesCasesFish(flags []flagInfo) string {
	var b strings.Builder
	for _, f := range flags {
		if len(f.Choices) == 0 {
			continue
		}
		fmt.Fprintf(&b, "        case %s\n            printf '%%s\\n' %s\n", f.Name, strings.Join(f.Choices, " "))
	}
	return b.String()
}

func choiceFlagNames(flags []flagInfo) string {
	var names []string
	for _, f := range flags {
		if len(f.Choices) > 0 {
			names = append(names, f.Name)
		}
	}
	return strings.Join(names, " ")
}

// Generate returns the completion script for shell ("bash", "zsh", or "fish").
// Generation is deterministic and does not read files, environment variables,
// or connect to MongoDB.
func Generate(shell string) (string, error) {
	flags := collectFlags()
	switch shell {
	case "bash":
		return generateBash(flags), nil
	case "zsh":
		return generateZsh(flags), nil
	case "fish":
		return generateFish(flags), nil
	default:
		return "", fmt.Errorf("unsupported shell %q: expected bash, zsh, or fish", shell)
	}
}

func generateBash(flags []flagInfo) string {
	valueFlags := joinNames(flags, func(f flagInfo) bool { return f.IsValue && !f.IsPassword })
	boolFlags := joinNames(flags, func(f flagInfo) bool { return f.Bool })
	fileFlags := joinNames(flags, func(f flagInfo) bool { return f.File })
	allFlags := strings.Join(allFlagCandidates(flags), " ")
	choiceFlags := choiceFlagNames(flags)

	var b strings.Builder
	b.WriteString(`# bash completion for mongo-go (outer CLI arguments only).
# Generated by "mongo-go completion bash"; do not edit, regenerate instead.

_mongo_go_flag_name() {
    local name="${1#--}"
    name="${name#-}"
    case "$name" in
        u) name=username ;;
        p) name=password ;;
        f) name=file ;;
        h) name=help ;;
        v) name=version ;;
        y) name=yes ;;
    esac
    printf '%s' "$name"
}

_mongo_go_contains() {
    case " $2 " in
        *" $1 "*) return 0 ;;
    esac
    return 1
}

_mongo_go_choices() {
    case "$1" in
`)
	b.WriteString(choicesCases(flags))
	b.WriteString(`    esac
}

_mongo_go_complete_files() {
    local mode="$1"
    local cur="$2"
    local prefix="$3"
    local cand uri
    COMPREPLY=()
    while IFS= read -r cand; do
        [ -n "$cand" ] || continue
        if [ -d "$cand" ]; then
            cand="${cand%/}/"
            COMPREPLY+=("${prefix}${cand}")
        elif [ "$mode" = "any" ]; then
            COMPREPLY+=("${prefix}${cand}")
        else
            case "$cand" in
                *.js|*.sql) COMPREPLY+=("${prefix}${cand}") ;;
            esac
        fi
    done < <(compgen -f -- "$cur")
    if [ "$mode" = "first" ]; then
        for uri in mongodb:// mongodb+srv:// completion; do
            case "$uri" in
                "$cur"*) COMPREPLY+=("${prefix}${uri}") ;;
            esac
        done
    fi
}

_mongo_go_completion() {
    local cur prev word name next flag val candidate choice shell
    local i after_dd expect positional first_pos
    local value_flags="`)
	b.WriteString(valueFlags)
	b.WriteString(`"
    local bool_flags="`)
	b.WriteString(boolFlags)
	b.WriteString(`"
    local file_flags="`)
	b.WriteString(fileFlags)
	b.WriteString(`"
    local choice_flags="`)
	b.WriteString(choiceFlags)
	b.WriteString(`"
    local all_flags="`)
	b.WriteString(allFlags)
	b.WriteString(`"

    COMPREPLY=()
    cur="${COMP_WORDS[COMP_CWORD]}"
    if [ "$COMP_CWORD" -gt 0 ]; then
        prev="${COMP_WORDS[$((COMP_CWORD - 1))]}"
    else
        prev=""
    fi

    after_dd=0
    expect=0
    positional=0
    first_pos=""
    i=1
    while [ "$i" -lt "$COMP_CWORD" ]; do
        word="${COMP_WORDS[$i]}"
        if [ "$expect" -eq 1 ]; then
            expect=0
            i=$((i + 1))
            continue
        fi
        if [ "$after_dd" -eq 1 ]; then
            positional=$((positional + 1))
            if [ "$positional" -eq 1 ]; then first_pos="$word"; fi
            i=$((i + 1))
            continue
        fi
        case "$word" in
            --) after_dd=1 ;;
            --*=*) ;;
            -*)
                name="$(_mongo_go_flag_name "$word")"
                if [ "$name" = "password" ]; then
                    if [ $((i + 1)) -lt "$COMP_CWORD" ]; then
                        next="${COMP_WORDS[$((i + 1))]}"
                        if [ "$next" != "--" ] && [ "${next#-}" = "$next" ]; then expect=1; fi
                    fi
                elif [ "$name" = "json" ]; then
                    if [ $((i + 1)) -lt "$COMP_CWORD" ]; then
                        next="${COMP_WORDS[$((i + 1))]}"
                        if [ "$next" = "relaxed" ] || [ "$next" = "canonical" ]; then expect=1; fi
                    fi
                elif _mongo_go_contains "$name" "$value_flags"; then
                    if [ $((i + 1)) -lt "$COMP_CWORD" ]; then expect=1; fi
                fi
                ;;
            *)
                positional=$((positional + 1))
                if [ "$positional" -eq 1 ]; then first_pos="$word"; fi
                ;;
        esac
        i=$((i + 1))
    done

    if [ -n "$cur" ] && [ "${cur#-}" != "$cur" ] && [ "${cur#*=}" != "$cur" ]; then
        flag="${cur%%=*}"
        val="${cur#*=}"
        name="$(_mongo_go_flag_name "$flag")"
        if _mongo_go_contains "$name" "$bool_flags"; then
            for candidate in true false; do
                case "$candidate" in
                    "$val"*) COMPREPLY+=("${flag}=${candidate}") ;;
                esac
            done
        elif _mongo_go_contains "$name" "$file_flags"; then
            _mongo_go_complete_files any "$val" "${flag}="
        elif _mongo_go_contains "$name" "$choice_flags"; then
            while IFS= read -r choice; do
                [ -n "$choice" ] || continue
                case "$choice" in
                    "$val"*) COMPREPLY+=("${flag}=${choice}") ;;
                esac
            done < <(_mongo_go_choices "$name")
        fi
        return 0
    fi

    if [ "$after_dd" -eq 0 ] && [ -n "$prev" ] && [ "${prev#-}" != "$prev" ] && [ "${prev#*=}" = "$prev" ]; then
        name="$(_mongo_go_flag_name "$prev")"
        if [ "$name" = "password" ]; then
            if [ "${cur#-}" = "$cur" ]; then
                return 0
            fi
        elif _mongo_go_contains "$name" "$value_flags"; then
            if _mongo_go_contains "$name" "$file_flags"; then
                _mongo_go_complete_files any "$cur" ""
            elif _mongo_go_contains "$name" "$choice_flags"; then
                while IFS= read -r choice; do
                    [ -n "$choice" ] || continue
                    case "$choice" in
                        "$cur"*) COMPREPLY+=("$choice") ;;
                    esac
                done < <(_mongo_go_choices "$name")
            fi
            return 0
        fi
    fi

    if [ "$after_dd" -eq 0 ] && [ -n "$cur" ] && [ "${cur#-}" != "$cur" ]; then
        for candidate in $all_flags; do
            case "$candidate" in
                "$cur"*) COMPREPLY+=("$candidate") ;;
            esac
        done
        return 0
    fi

    if [ "$first_pos" = "completion" ] && [ "$positional" -eq 1 ]; then
        for shell in bash zsh fish; do
            case "$shell" in
                "$cur"*) COMPREPLY+=("$shell") ;;
            esac
        done
        return 0
    fi
    if [ "$positional" -eq 0 ]; then
        _mongo_go_complete_files first "$cur" ""
    else
        _mongo_go_complete_files any "$cur" ""
    fi
    return 0
}

complete -F _mongo_go_completion mongo-go
`)
	return b.String()
}

func generateZsh(flags []flagInfo) string {
	valueFlags := joinNames(flags, func(f flagInfo) bool { return f.IsValue && !f.IsPassword })
	boolFlags := joinNames(flags, func(f flagInfo) bool { return f.Bool })
	fileFlags := joinNames(flags, func(f flagInfo) bool { return f.File })
	choiceFlags := choiceFlagNames(flags)
	allFlags := shellQuoteList(allFlagCandidates(flags))

	// Zsh arrays are space-separated; turn the space joined lists into array
	// literals safely (flag names contain no spaces).
	toArray := func(s string) string {
		if s == "" {
			return ""
		}
		parts := strings.Fields(s)
		for i, p := range parts {
			parts[i] = "'" + strings.ReplaceAll(p, "'", "'\\''") + "'"
		}
		return strings.Join(parts, " ")
	}

	var b strings.Builder
	b.WriteString(`#compdef mongo-go
# zsh completion for mongo-go (outer CLI arguments only).
# Generated by "mongo-go completion zsh"; do not edit, regenerate instead.

_mongo_go_flag_name() {
    local name="${1#--}"
    name="${name#-}"
    case "$name" in
        u) name=username ;;
        p) name=password ;;
        f) name=file ;;
        h) name=help ;;
        v) name=version ;;
        y) name=yes ;;
    esac
    REPLY="$name"
}

_mongo_go_choices() {
    case "$1" in
`)
	b.WriteString(choicesCasesZsh(flags))
	b.WriteString(`    esac
}

_mongo_go_complete_files() {
    local mode="$1"
    if [[ "$mode" == "first" ]]; then
        _files -g '*.(js|sql)'
        compadd -- completion mongodb:// mongodb+srv://
    else
        _files
    fi
}

_mongo_go() {
    local cur prev word name next flag val
    local after_dd expect positional first_pos i
    local -a all_flags value_flags bool_flags file_flags choice_flags reply
    all_flags=(`)
	b.WriteString(allFlags)
	b.WriteString(`)
    value_flags=(`)
	b.WriteString(toArray(valueFlags))
	b.WriteString(`)
    bool_flags=(`)
	b.WriteString(toArray(boolFlags))
	b.WriteString(`)
    file_flags=(`)
	b.WriteString(toArray(fileFlags))
	b.WriteString(`)
    choice_flags=(`)
	b.WriteString(toArray(choiceFlags))
	b.WriteString(`)

    cur="$PREFIX"
    if [[ -z "$cur" && -n "${words[CURRENT]}" ]]; then
        cur="${words[CURRENT]}"
    fi

    after_dd=0
    expect=0
    positional=0
    first_pos=""
    for (( i = 2; i < CURRENT; i++ )); do
        word="${words[i]}"
        if (( expect )); then
            expect=0
            continue
        fi
        if (( after_dd )); then
            positional=$((positional + 1))
            if (( positional == 1 )); then first_pos="$word"; fi
            continue
        fi
        if [[ "$word" == "--" ]]; then
            after_dd=1
        elif [[ "$word" == --*=* ]]; then
            :
        elif [[ "$word" == -* ]]; then
            _mongo_go_flag_name "$word"
            name="$REPLY"
            if [[ "$name" == password ]]; then
                if (( i + 1 < CURRENT )); then
                    next="${words[i + 1]}"
                    if [[ "$next" != "--" && "$next" != -* ]]; then expect=1; fi
                fi
            elif [[ "$name" == json ]]; then
                if (( i + 1 < CURRENT )); then
                    next="${words[i + 1]}"
                    if [[ "$next" == relaxed || "$next" == canonical ]]; then expect=1; fi
                fi
            elif [[ ${value_flags[(Ie)$name]} -gt 0 ]]; then
                if (( i + 1 < CURRENT )); then expect=1; fi
            fi
        else
            positional=$((positional + 1))
            if (( positional == 1 )); then first_pos="$word"; fi
        fi
    done

    if (( CURRENT > 2 )); then
        prev="${words[CURRENT-1]}"
    else
        prev=""
    fi

    if [[ "$cur" == -*=* ]]; then
        flag="${cur%%=*}"
        val="${cur#*=}"
        _mongo_go_flag_name "$flag"
        name="$REPLY"
        if [[ ${bool_flags[(Ie)$name]} -gt 0 ]]; then
            compset -P '*=' || true
            compadd -- true false
        elif [[ ${file_flags[(Ie)$name]} -gt 0 ]]; then
            compset -P '*=' || true
            _files
        elif [[ ${choice_flags[(Ie)$name]} -gt 0 ]]; then
            compset -P '*=' || true
            _mongo_go_choices "$name"
            if (( ${#reply} > 0 )); then
                compadd -- "${reply[@]}"
            fi
        fi
        return 0
    fi

    if (( after_dd == 0 )) && [[ -n "$prev" && "$prev" == -* && "$prev" != *=* ]]; then
        _mongo_go_flag_name "$prev"
        name="$REPLY"
        if [[ "$name" == password ]]; then
            if [[ "$cur" != -* ]]; then
                return 0
            fi
        elif [[ ${value_flags[(Ie)$name]} -gt 0 ]]; then
            if [[ ${file_flags[(Ie)$name]} -gt 0 ]]; then
                _files
            elif [[ ${choice_flags[(Ie)$name]} -gt 0 ]]; then
                _mongo_go_choices "$name"
                if (( ${#reply} > 0 )); then
                    compadd -- "${reply[@]}"
                fi
            fi
            return 0
        fi
    fi

    if (( after_dd == 0 )) && [[ "$cur" == -* ]]; then
        compadd -- "${all_flags[@]}"
        return 0
    fi

    if [[ "$first_pos" == "completion" && positional -eq 1 ]]; then
        compadd -- bash zsh fish
    elif (( positional == 0 )); then
        _mongo_go_complete_files first
    else
        _mongo_go_complete_files any
    fi
    return 0
}

if [[ "${funcstack[1]}" == "_mongo-go" ]]; then
    _mongo_go "$@"
else
    compdef _mongo_go mongo-go 2>/dev/null || true
fi
`)
	return b.String()
}

func generateFish(flags []flagInfo) string {
	valueFlags := joinNames(flags, func(f flagInfo) bool { return f.IsValue && !f.IsPassword })
	boolFlags := joinNames(flags, func(f flagInfo) bool { return f.Bool })
	fileFlags := joinNames(flags, func(f flagInfo) bool { return f.File })
	choiceFlags := choiceFlagNames(flags)
	allFlags := shellQuoteList(allFlagCandidates(flags))

	var b strings.Builder
	b.WriteString(`# fish completion for mongo-go (outer CLI arguments only).
# Generated by "mongo-go completion fish"; do not edit, regenerate instead.

function __mongo_go_flag_name
    set -l name (string replace -r '^--?' '' -- $argv[1])
    switch $name
        case u
            echo username
        case p
            echo password
        case f
            echo file
        case h
            echo help
        case v
            echo version
        case y
            echo yes
        case '*'
            echo $name
    end
end

function __mongo_go_is_value_flag
    contains -- $argv[1] `)
	b.WriteString(valueFlags)
	b.WriteString(`
end

function __mongo_go_is_bool_flag
    contains -- $argv[1] `)
	b.WriteString(boolFlags)
	b.WriteString(`
end

function __mongo_go_is_file_flag
    contains -- $argv[1] `)
	b.WriteString(fileFlags)
	b.WriteString(`
end

function __mongo_go_is_choice_flag
    contains -- $argv[1] `)
	b.WriteString(choiceFlags)
	b.WriteString(`
end

function __mongo_go_choices
    switch $argv[1]
`)
	b.WriteString(choicesCasesFish(flags))
	b.WriteString(`    end
end

function __mongo_go_matches
    if test (count $argv) -lt 2
        return
    end
    set -l prefix $argv[1]
    set -l cands $argv[2..-1]
    for cand in $cands
        if test -z "$prefix"
            echo $cand
        else if test (string sub -l (string length -- "$prefix") -- "$cand") = "$prefix"
            echo $cand
        end
    end
end

function __mongo_go_files
    set -l mode $argv[1]
    set -l prefix $argv[2]
    for raw in (__fish_complete_path "$prefix")
        set -l path (string replace -r '\t.*$' '' -- $raw)
        test -n "$path"; or continue
        if test "$mode" = any
            echo $path
        else if string match -q -- '*/' $path
            echo $path
        else
            switch $path
                case '*.js' '*.sql'
                    echo $path
            end
        end
    end
end

function __mongo_go_complete
    set -l tokens (commandline -opc)
    set -l cur (commandline -ct)
    set -l token_count (count $tokens)
    set -l all_flags `)
	b.WriteString(allFlags)
	b.WriteString(`

    set -l after_dd 0
    set -l expect 0
    set -l positional 0
    set -l first_pos ''
    set -l i 2
    while test $i -le $token_count
        set -l word $tokens[$i]
        if test $expect -eq 1
            set expect 0
            set i (math $i + 1)
            continue
        end
        if test $after_dd -eq 1
            set positional (math $positional + 1)
            if test $positional -eq 1
                set first_pos $word
            end
            set i (math $i + 1)
            continue
        end
        if test "$word" = "--"
            set after_dd 1
        else if string match -q -- '--*=*' $word
            # --flag=value already carries its value
        else if string match -q -- '-*' $word
            set -l name (__mongo_go_flag_name $word)
            if test "$name" = password
                if test (math $i + 1) -le $token_count
                    set -l next $tokens[(math $i + 1)]
                    if test "$next" != "--"; and not string match -q -- '-*' $next
                        set expect 1
                    end
                end
            else if test "$name" = json
                if test (math $i + 1) -le $token_count
                    set -l next $tokens[(math $i + 1)]
                    if test "$next" = relaxed -o "$next" = canonical
                        set expect 1
                    end
                end
            else if __mongo_go_is_value_flag $name
                if test (math $i + 1) -le $token_count
                    set expect 1
                end
            end
        else
            set positional (math $positional + 1)
            if test $positional -eq 1
                set first_pos $word
            end
        end
        set i (math $i + 1)
    end

    if string match -q -- '-*=*' $cur
        set -l parts (string split -m 1 '=' -- $cur)
        set -l flagpart $parts[1]
        set -l val ''
        if test (count $parts) -ge 2
            set val $parts[2]
        end
        set -l name (__mongo_go_flag_name $flagpart)
        if __mongo_go_is_bool_flag $name
            for cand in true false
                if test -z "$val"; or test (string sub -l (string length -- "$val") -- $cand) = "$val"
                    echo "$flagpart=$cand"
                end
            end
        else if __mongo_go_is_file_flag $name
            set -l paths (__mongo_go_files any "$val")
            for path in $paths
                echo "$flagpart=$path"
            end
        else if __mongo_go_is_choice_flag $name
            set -l choices (__mongo_go_choices $name)
            for cand in $choices
                if test -z "$val"; or test (string sub -l (string length -- "$val") -- $cand) = "$val"
                    echo "$flagpart=$cand"
                end
            end
        end
        return
    end

    set -l prev ''
    if test $token_count -ge 2
        set prev $tokens[-1]
    end
    if test $after_dd -eq 0; and test -n "$prev"; and string match -q -- '-*' $prev; and not string match -q -- '-*=*' $prev
        set -l prev_name (__mongo_go_flag_name $prev)
        if test "$prev_name" = password
            if not string match -q -- '-*' $cur
                return
            end
        else if __mongo_go_is_value_flag $prev_name
            if __mongo_go_is_file_flag $prev_name
                set -l cands (__mongo_go_files any "$cur")
                __mongo_go_matches "$cur" $cands
            else if __mongo_go_is_choice_flag $prev_name
                set -l cands (__mongo_go_choices $prev_name)
                __mongo_go_matches "$cur" $cands
            end
            return
        end
    end

    if test $after_dd -eq 0; and string match -q -- '-*' $cur
        __mongo_go_matches "$cur" $all_flags
        return
    end

    if test "$first_pos" = completion; and test $positional -eq 1
        __mongo_go_matches "$cur" bash zsh fish
    else if test $positional -eq 0
        set -l cands (__mongo_go_files scripts "$cur")
        __mongo_go_matches "$cur" $cands
        __mongo_go_matches "$cur" completion mongodb:// mongodb+srv://
    else
        set -l cands (__mongo_go_files any "$cur")
        __mongo_go_matches "$cur" $cands
    end
end

complete -c mongo-go -f -a '(__mongo_go_complete)'
`)
	return b.String()
}
