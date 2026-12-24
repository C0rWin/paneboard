# Regenerate: go build -o paneboard . && vhs docs/comments.tape
Output docs/comments.gif

Set Shell "bash"
Set FontSize 15
Set Width 1600
Set Height 860
Set Padding 16
Set Theme "Dracula"
Set TypingSpeed 40ms
Set CursorBlink false

Hide
Type `unset NO_COLOR CI && export PATH="$PWD:$PATH" TERM=xterm-256color COLORTERM=truecolor PS1='$ ' && clear` Enter
Show

Type "paneboard demo" Sleep 400ms Enter
Sleep 2000ms

# Review the Terraform session's files: open one.
Type "/" Sleep 300ms
Type "terraform" Enter Sleep 1500ms
Type "e" Sleep 2000ms
Down Sleep 400ms
Down Sleep 400ms
Down Sleep 800ms
Enter Sleep 1800ms

# Move to a line and comment on it.
Down Sleep 500ms
Down Sleep 800ms
Type "c" Sleep 500ms
Type "Why a variable? Staging never changes this range." Sleep 400ms
Enter Sleep 2000ms

# The next file gets one too; comments pile up until they are sent.
Right Sleep 1500ms
Down Sleep 400ms
Down Sleep 400ms
Down Sleep 800ms
Type "c" Sleep 500ms
Type "Keep DNS hostnames off until the resolver moves." Sleep 400ms
Enter Sleep 2000ms

# The list counts them per file.
Escape Sleep 2500ms

# r puts every comment in the reply, each with its code; enter sends it.
Type "r" Sleep 4500ms
Enter Sleep 1500ms

# The agent has them as its new request and is at work on it.
Escape Sleep 4000ms
Escape Sleep 600ms
Type "q" Sleep 500ms
