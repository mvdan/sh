# ~/.bashrc: executed by bash(1) for non-login shells.

# If not running interactively, don't do anything
case $- in
*i*) ;;
*) return ;;
esac

# History
HISTCONTROL=ignoreboth:erasedups
HISTSIZE=100000
HISTFILESIZE=200000
HISTTIMEFORMAT='%F %T '
HISTIGNORE='ls:ll:cd:pwd:exit:clear:history'
shopt -s histappend cmdhist

# Shell options
shopt -s checkwinsize globstar autocd cdspell dirspell 2>/dev/null
set -o noclobber

# Environment
export EDITOR=vim
export VISUAL="$EDITOR"
export PAGER=less
export LESS='-R -F -X -i'
export GOPATH="$HOME/go"

path_prepend() {
	local dir
	for dir; do
		[[ -d $dir ]] || continue
		case ":$PATH:" in
		*":$dir:"*) ;;
		*) PATH="$dir${PATH:+:$PATH}" ;;
		esac
	done
}
path_prepend "$GOPATH/bin" "$HOME/.cargo/bin" "$HOME/.local/bin" "$HOME/bin"
export PATH

# Colors
if [[ -x /usr/bin/dircolors ]]; then
	if [[ -r ~/.dircolors ]]; then
		eval "$(dircolors -b ~/.dircolors)"
	else
		eval "$(dircolors -b)"
	fi
	alias ls='ls --color=auto'
	alias grep='grep --color=auto'
	alias diff='diff --color=auto'
fi

# Aliases
alias ll='ls -alFh'
alias la='ls -A'
alias l='ls -CF'
alias ..='cd ..'
alias ...='cd ../..'
alias g=git
alias gs='git status -sb'
alias gd='git diff'
alias gl='git log --oneline --graph --decorate -20'
alias k=kubectl
alias dc='docker compose'
alias please='sudo $(history -p !!)'
alias alert='notify-send --urgency=low -i "$([ $? = 0 ] && echo terminal || echo error)" "$(history | tail -n1 | sed -e '\''s/^\s*[0-9]\+\s*//;s/[;&|]\s*alert$//'\'')"'

[[ -f ~/.bash_aliases ]] && . ~/.bash_aliases

# Functions
mkcd() {
	mkdir -p -- "$1" && cd -- "$1"
}

up() {
	local n="${1:-1}" path=""
	if [[ ! $n =~ ^[0-9]+$ ]]; then
		echo "usage: up [N]" >&2
		return 1
	fi
	while ((n-- > 0)); do
		path+="../"
	done
	cd "${path:-.}" || return
}

extract() {
	local f
	for f; do
		if [[ ! -f $f ]]; then
			echo "extract: '$f' is not a file" >&2
			continue
		fi
		case ${f,,} in
		*.tar.bz2 | *.tbz2) tar xjf "$f" ;;
		*.tar.gz | *.tgz) tar xzf "$f" ;;
		*.tar.xz | *.txz) tar xJf "$f" ;;
		*.tar.zst) tar --zstd -xf "$f" ;;
		*.tar) tar xf "$f" ;;
		*.bz2) bunzip2 "$f" ;;
		*.gz) gunzip "$f" ;;
		*.zip) unzip "$f" ;;
		*.7z) 7z x "$f" ;;
		*) echo "extract: don't know how to extract '$f'" >&2 ;;
		esac
	done
}

# Print the duration of the last command if it took long.
__timer_start() {
	: "${__timer:=$SECONDS}"
}
trap '__timer_start' DEBUG

__git_branch() {
	local branch
	branch=$(git symbolic-ref --short HEAD 2>/dev/null) ||
		branch=$(git rev-parse --short HEAD 2>/dev/null) ||
		return
	local dirty=""
	[[ -n $(git status --porcelain --untracked-files=no 2>/dev/null) ]] && dirty="*"
	printf ' (%s%s)' "$branch" "$dirty"
}

__prompt_command() {
	local status=$?
	local elapsed=$((SECONDS - ${__timer:-$SECONDS}))
	unset __timer
	history -a

	local reset='\[\e[0m\]' red='\[\e[31m\]' green='\[\e[32m\]'
	local blue='\[\e[34m\]' yellow='\[\e[33m\]' grey='\[\e[90m\]'

	PS1=""
	[[ -n ${VIRTUAL_ENV:-} ]] && PS1+="${grey}(${VIRTUAL_ENV##*/})${reset} "
	if [[ -n ${SSH_CONNECTION:-} ]]; then
		PS1+="${yellow}\u@\h${reset}:"
	fi
	PS1+="${blue}\w${reset}"
	PS1+="${green}$(__git_branch)${reset}"
	if ((elapsed >= 5)); then
		PS1+=" ${grey}${elapsed}s${reset}"
	fi
	if ((status != 0)); then
		PS1+=" ${red}[$status]${reset}"
	fi
	PS1+="\n\$ "
}
PROMPT_COMMAND="__prompt_command${PROMPT_COMMAND:+; $PROMPT_COMMAND}"

# Completion
if ! shopt -oq posix; then
	if [[ -f /usr/share/bash-completion/bash_completion ]]; then
		. /usr/share/bash-completion/bash_completion
	elif [[ -f /etc/bash_completion ]]; then
		. /etc/bash_completion
	fi
fi

_widget_complete() {
	local cur prev words cword
	cur="${COMP_WORDS[COMP_CWORD]}"
	prev="${COMP_WORDS[COMP_CWORD - 1]}"
	local commands="build test run deploy logs status help"
	local global_opts="--verbose --quiet --config --help --version"

	case "$prev" in
	--config | -c)
		mapfile -t COMPREPLY < <(compgen -f -X '!*.@(yaml|yml|toml)' -- "$cur")
		return
		;;
	deploy)
		local envs
		envs=$(widget envs --names 2>/dev/null)
		COMPREPLY=($(compgen -W "$envs" -- "$cur"))
		return
		;;
	logs)
		COMPREPLY=($(compgen -W "--follow --since --tail" -- "$cur"))
		return
		;;
	esac

	local i cmd=""
	for ((i = 1; i < COMP_CWORD; i++)); do
		if [[ ${COMP_WORDS[i]} != -* ]]; then
			cmd=${COMP_WORDS[i]}
			break
		fi
	done

	if [[ -z $cmd ]]; then
		if [[ $cur == -* ]]; then
			COMPREPLY=($(compgen -W "$global_opts" -- "$cur"))
		else
			COMPREPLY=($(compgen -W "$commands" -- "$cur"))
		fi
	fi
}
complete -o default -F _widget_complete widget

# Local overrides
for f in ~/.bashrc.d/*.bash; do
	[[ -r $f ]] && . "$f"
done
unset f
