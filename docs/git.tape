# Regenerate: go build -o paneboard . && vhs docs/git.tape
Output docs/git.gif

Set Shell "bash"
Set FontSize 15
Set Width 1600
Set Height 860
Set Padding 16
Set Theme "Dracula"
Set TypingSpeed 45ms
Set CursorBlink false

Hide
Type `unset NO_COLOR CI && export PATH="$PWD:$PATH" TERM=xterm-256color COLORTERM=truecolor PS1='$ ' && clear` Enter
Show

Type "paneboard demo" Sleep 400ms Enter
Sleep 2500ms

# Branch, ahead/behind, the PR with its checks and comments, then the session's diff.
Type "/" Sleep 300ms
Type "auth" Enter Sleep 3s
Type "d" Sleep 3s
Ctrl+D Sleep 1500ms
Ctrl+D Sleep 1500ms
Type "d" Sleep 1s
Escape Sleep 800ms

# What the session has committed since it started.
Type "/" Sleep 300ms
Type "terraform" Enter Sleep 2500ms
Type "d" Sleep 2500ms
Escape Sleep 800ms
Escape Sleep 800ms

# Two agents editing the same files.
Type "/" Sleep 300ms
Type "web" Enter Sleep 3s
Escape Sleep 600ms
Type "q" Sleep 500ms
