# Adapted from vm-1 for nickstradlab.
typeset -U path
path=("$HOME/.local/bin" $path)
autoload -Uz compinit && compinit
HISTFILE=~/.zsh_history
HISTSIZE=10000
SAVEHIST=10000
setopt SHARE_HISTORY HIST_IGNORE_DUPS HIST_IGNORE_SPACE
PROMPT='%F{green}%n@%m%f:%F{blue}%~%f%# '
bindkey -v

alias cls='clear; ls'
alias grep='grep --color=auto'
alias la='ls -A'
alias l='ls -CF'
alias k='K3S_CONFIG_FILE=/dev/null k3s kubectl --kubeconfig "$HOME/.kube/lab-platform.yaml"'
tool_tips() { glow "$HOME/AI/writeups/shell-tools.md" "$@"; }
prompt_tips() { starship explain; }

if [[ -t 0 && -t 1 ]]; then
    alias ls='eza --icons=auto'
    alias ll='eza -alF --git --group-directories-first'
    alias cat='bat --paging=never'
    export BAT_PAGER='less -RF'
    eval "$(starship init zsh)"
    eval "$(zoxide init zsh)"
    source <(fzf --zsh)
    if [[ -z ${NO_TOOL_TIPS:-} && ${LAB_TIPS_TTY:-} != "$TTY" ]]; then
        export LAB_TIPS_TTY="$TTY"
        tool_tips
    fi
fi


# Added by Antigravity CLI installer
export PATH="/home/nick/.local/bin:$PATH"
