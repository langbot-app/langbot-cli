"""Exercise system settings only on a disposable hosted runner."""

import os
import socket
import subprocess
import sys


def scutil(commands):
    subprocess.run(["sudo", "scutil"], input=commands, text=True, check=True)


def main():
    if os.environ.get("RUNNER_ENVIRONMENT") != "github-hosted":
        raise SystemExit("requires a disposable GitHub-hosted runner")
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    endpoint = f"127.0.0.1:{port}"
    if sys.platform == "darwin":
        key = "State:/Network/Global/Proxies"
        backup = "State:/lbctl-test/Proxies"
        scutil(f"get {key}\nset {backup}\nd.init\nd.add HTTPEnable # 1\n"
               f"d.add HTTPProxy 127.0.0.1\nd.add HTTPPort # {port}\nset {key}\n")

        def restore():
            scutil(f"get {backup}\nset {key}\nremove {backup}\n")
    elif sys.platform == "win32":
        import winreg
        key = winreg.OpenKey(winreg.HKEY_CURRENT_USER,
                             r"Software\Microsoft\Windows\CurrentVersion\Internet Settings",
                             0, winreg.KEY_READ | winreg.KEY_SET_VALUE)
        previous = {}
        for name, kind, value in [("ProxyServer", winreg.REG_SZ, endpoint),
                                  ("ProxyOverride", winreg.REG_SZ, ""),
                                  ("ProxyEnable", winreg.REG_DWORD, 1)]:
            try:
                previous[name] = winreg.QueryValueEx(key, name)
            except FileNotFoundError:
                previous[name] = None
            winreg.SetValueEx(key, name, 0, kind, value)

        def restore():
            for name, original in previous.items():
                if original is None:
                    winreg.DeleteValue(key, name)
                else:
                    winreg.SetValueEx(key, name, 0, original[1], original[0])
            key.Close()
    else:
        raise SystemExit("requires macOS or Windows")
    try:
        subprocess.run(["go", "test", "-count=1", "-v", "./internal/deploy",
                        "-run", "^TestHostedSystemProxy$"], check=True,
                       env={**os.environ, "LBCTL_TEST_PROXY": endpoint, "LBCTL_TEST_PYTHON": sys.executable})
    finally:
        restore()


if __name__ == "__main__":
    main()
