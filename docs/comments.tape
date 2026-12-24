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

# Move to a line and comment on it; a comment can run over several lines.
Down Sleep 500ms
Down Sleep 800ms
Type "c" Sleep 500ms
Type "Why a variable?" Sleep 300ms
Ctrl+J
Type "Staging never changes this range." Sleep 400ms
Enter Sleep 1800ms

# In the next file, v marks a range of lines for one comment.
Right Sleep 1500ms
Down Sleep 400ms
Down Sleep 500ms
Type "v" Sleep 500ms
Down Sleep 800ms
Type "c" Sleep 500ms
Type "Keep DNS hostnames off until the resolver moves." Sleep 400ms
Enter Sleep 1800ms

# The list counts them per file; r puts them all in the reply, enter sends it.
Escape Sleep 2000ms
Type "r" Sleep 4000ms
Enter Sleep 1000ms

# The agent rewrites one of the lines: that comment turns ✓, the other stays ○.
Escape Sleep 8000ms
Type "e" Sleep 2500ms
Down Sleep 300ms
Down Sleep 300ms
Down Sleep 600ms
Enter Sleep 2500ms
Right Sleep 2500ms
Escape Sleep 600ms
Escape Sleep 600ms
Escape Sleep 600ms
Type "q" Sleep 500ms
