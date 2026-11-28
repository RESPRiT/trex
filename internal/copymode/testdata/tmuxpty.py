# A tmux client on a pty, for the tmux comparison's mouse cases
# (tmux_mouse_compare_test.go): run as
#     python3 -I tmuxpty.py COLS ROWS tmux -L SOCKET attach
# It starts the command on a pty of that size, then for each line read
# from stdin writes the bytes it names (Python escapes, such as
# \x1b[<0;3;2M) to the pty, waits for tmux to act on them, and prints
# "ok". It drains the pty meanwhile, and ends the client at end of input.
import os, pty, select, signal, struct, sys, termios, fcntl, threading, time

cols, rows, argv = int(sys.argv[1]), int(sys.argv[2]), sys.argv[3:]
pid, fd = pty.fork()
if pid == 0:
    os.environ["TERM"] = "xterm-256color"
    os.execvp(argv[0], argv)
fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
done = False


def drain():
    while not done:
        r, _, _ = select.select([fd], [], [], 0.1)
        if r:
            try:
                os.read(fd, 65536)
            except OSError:
                return


threading.Thread(target=drain, daemon=True).start()
time.sleep(0.5)
print("ok", flush=True)
try:
    for line in sys.stdin:
        os.write(fd, line.rstrip("\n").encode().decode("unicode_escape").encode())
        time.sleep(0.15)
        print("ok", flush=True)
finally:
    done = True
    try:
        os.kill(pid, signal.SIGTERM)
    except OSError:
        pass
