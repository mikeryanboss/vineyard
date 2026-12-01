### 2026-12-01T14:40
[STARTED] Spiking candidate 2 first: the server replaces itself with `exec`. It keeps the process ID, so the programs stay its children, which candidate 3 loses and candidate 1 needs a second process for.

### 2026-12-01T14:43
[FINDINGS] Spike `.grapes/99/spike/main.go` (copy of the run in `.grapes/99/tmp/`): a server runs Claude Code 2.1.333 on a pseudo-terminal, mirrors it into a `charmbracelet/x/vt` emulator, answers the OSC 7501 probe, and keeps the last 1 MB of output. On SIGUSR1 it dups the pseudo-terminal descriptor (no close-on-exec), writes its state to a file, and execs itself as `adopt`. The successor replays the output into a fresh emulator, drops whatever the emulator answers meanwhile, leaves the probe unanswered, resizes one row and back, and `wait4`s the program's process ID. Run log:
```
14:41:49.919 pid 427051: started pid 427067
14:42:05.389 pid 427051: handing over: pty fd 7, 2650 bytes of output
14:42:05.391 pid 427051: dropped "\x1b[?62;1;6;22c" answered during replay
14:42:05.542 pid 427051: adopted pid 427067, replayed 2650 bytes, status "state=done:app=claude-code"
14:42:13.859 pid 427051: program exited: <nil>, status 0
```
- Before the switch Claude Code answered "first answer". After it, the screen showed the conversation as before, a new prompt got "● second answer", status reports kept coming (`done`), and `/exit` ended the program; the successor saw it exit with status 0.
- The emulator answers device-attribute queries in the replayed output (1 to 2 answers per replay in three runs). Typed into the program, they would arrive as stray input: they must be dropped, and the probe left unanswered.
- The status came back from the replayed reports here, but 1 MB of output may no longer hold the last report: pass the status in the state.
- 150 ms from signal to adoption with 2.6 KB of output.
Candidates not spiked, from their known costs: a holder process (herdr) keeps programs alive across a crash of the server too, but adds a second process and a protocol between the two, about 500 lines in herdr. File-descriptor passing to a new server keeps the descriptors but not parenthood: the new server cannot `wait` for the programs and learns of an exit only from the terminal closing, without its status. Neither solves something `exec` leaves open, except surviving a crash.

### 2026-12-01T14:44
[DECISION] Build the `exec` handover: #101. It needs no new process, works without `/proc` (so also on macOS), and keeps exit statuses. Its risk, a successor that fails while adopting hangs up the programs, is named in #101 with the rule that one terminal's failed adoption ends only that terminal. A crash of the server still ends its agents, as today.
