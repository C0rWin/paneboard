# Regenerate: go build -o paneboard . && vhs docs/files.tape
Output docs/files.gif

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

# Every file the session changed; pick one and read only its diff.
Type "/" Sleep 300ms
Type "terraform" Enter Sleep 2s
Type "e" Sleep 2500ms
Down Sleep 600ms
Down Sleep 600ms
Down Sleep 1s
Enter Sleep 2000ms
# Comment on a line; comments pile up across files until you send them.
Down Sleep 500ms
Down Sleep 500ms
Type "c" Sleep 400ms
Type "Why a variable? Staging never changes this range." Sleep 300ms
Enter Sleep 2000ms
# Step through the next files without leaving the diff.
Right Sleep 1500ms
Right Sleep 1500ms
Escape Sleep 1200ms
# Files git has no diff for: one outside the repository shows as it is.
Type "G" Sleep 800ms
Up Sleep 800ms
Enter Sleep 2000ms
# r puts every comment in the reply to the session.
Type "r" Sleep 3500ms
Escape Sleep 800ms
Escape Sleep 800ms
Escape Sleep 800ms
Escape Sleep 600ms

# A file another agent is editing too is marked in the list.
Type "/" Sleep 300ms
Type "flaky" Enter Sleep 1500ms
Type "e" Sleep 3s
Escape Sleep 600ms
Escape Sleep 600ms
Type "q" Sleep 500ms
