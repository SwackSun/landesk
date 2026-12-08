"""LANDesk X11 desktop interface. The Go worker owns LAN authentication and credentials."""
import datetime as dt
import json
import os
import queue
import shutil
import socket
import subprocess
import threading
import tkinter as tk
from tkinter import font, messagebox, simpledialog, ttk

LANDESK = "/usr/bin/landesk"


def stamp(value):
    return dt.datetime.fromisoformat(value.replace("Z", "+00:00")).astimezone() if value else None


def date(value):
    return stamp(value).strftime("%Y-%m-%d %H:%M:%S") if value else "—"


def span(record):
    if record.get("Active"):
        end = dt.datetime.now().astimezone()
    elif record.get("End"):
        end = stamp(record["End"])
    else:
        return "—"
    seconds = max(0, int((end - stamp(record["Start"])).total_seconds()))
    return f"{seconds // 3600:02}:{seconds // 60 % 60:02}:{seconds % 60:02}"


class PasswordDialog(simpledialog.Dialog):
    def __init__(self, parent, peer, changed=False):
        self.peer = peer
        self.changed = changed
        super().__init__(parent, title="连接到远端设备")

    def body(self, parent):
        bg = ttk.Style(self).lookup("TFrame", "background")
        self.content = parent
        parent.configure(background=bg)
        self.configure(background=bg)
        ttk.Label(parent, text=self.peer, wraplength=320).pack(anchor="w", pady=(4, 14))
        ttk.Label(parent, text="对方当前显示的连接码").pack(anchor="w")
        self.entry = ttk.Entry(parent, show="•", width=33)
        self.entry.pack(fill="x", pady=4)
        if self.changed:
            ttk.Label(parent, text="设备身份或配对记录已变化，请重新配对。").pack(anchor="w")
        return self.entry

    def buttonbox(self):
        bar = ttk.Frame(self)
        bar.pack(fill="x", padx=9, pady=8)
        self.submit = ttk.Button(bar, text="连接", style="Primary.TButton", command=self.ok)
        self.submit.pack(side="right")
        ttk.Button(bar, text="取消", command=self.cancel).pack(side="right", padx=5)
        self.field = tk.StringVar(self)
        self.entry.configure(textvariable=self.field)
        self.field.trace_add("write", self.check)
        self.check()
        self.bind("<Return>", self.ok)
        self.bind("<Escape>", self.cancel)

    def check(self, *_):
        self.submit.state(["!disabled" if self.entry.get() else "disabled"])

    def validate(self):
        return bool(self.entry.get())

    def apply(self):
        self.result = self.entry.get()


class Entry(ttk.Entry):
    def __init__(self, parent, prompt):
        super().__init__(parent)
        self.prompt = prompt
        self.hint = False
        self.bind("<FocusIn>", self.activate)
        self.bind("<FocusOut>", self.placeholder)
        self.placeholder()

    def activate(self, event=None):
        if self.hint:
            self.delete(0, "end")
            self.hint = False
        self.configure(style="TEntry")

    def placeholder(self, event=None):
        if not self.get() and str(self.tk.call("focus", "-displayof", self)) != str(self):
            self.configure(style="Hint.TEntry")
            self.insert(0, self.prompt)
            self.hint = True

    def value(self):
        return "" if self.hint else self.get()

    def set(self, value):
        self.activate()
        self.delete(0, "end")
        self.insert(0, value)
        self.placeholder()


def describe(widget, text):
    tip = None

    def show(_):
        nonlocal tip
        if tip is not None:
            return
        tip = tk.Toplevel(widget)
        tip.overrideredirect(True)
        tip.geometry(f"+{widget.winfo_rootx()}+{widget.winfo_rooty()+widget.winfo_height()}")
        ttk.Label(tip, text=text() if callable(text) else text, relief="solid", padding=(6, 3)).pack()

    def hide(_):
        nonlocal tip
        if tip is not None:
            if tip.winfo_exists():
                tip.destroy()
            tip = None

    for event in ("<Enter>", "<FocusIn>"):
        widget.bind(event, show, add="+")
    for event in ("<Leave>", "<FocusOut>", "<Destroy>"):
        widget.bind(event, hide, add="+")


class Rows(ttk.Frame):
    def __init__(self, parent):
        super().__init__(parent)
        self.canvas = tk.Canvas(self, highlightthickness=0)
        bar = ttk.Scrollbar(self, command=self.canvas.yview)
        self.rowconfigure(1, weight=1)
        self.columnconfigure(0, weight=1)
        ttk.Frame(self, height=1, style="Divider.TFrame").grid(row=0, columnspan=2, sticky="ew")
        self.canvas.grid(row=1, column=0, sticky="nsew")
        bar.grid(row=1, column=1, sticky="ns")

        def show_scroll(first, last):
            bar.set(first, last)
            if float(first) <= 0 and float(last) >= 1:
                bar.grid_remove()
            else:
                bar.grid()

        self.canvas.configure(yscrollcommand=show_scroll)
        self.body = ttk.Frame(self.canvas)
        self.bind_all("<Button-4>", self.scroll, add="+")
        self.bind_all("<Button-5>", self.scroll, add="+")
        window = self.canvas.create_window(0, 0, anchor="nw", window=self.body)
        self.canvas.bind("<Configure>", lambda e: self.canvas.itemconfigure(window, width=e.width))
        self.body.bind("<Configure>", lambda _: self.canvas.configure(scrollregion=self.canvas.bbox("all")))

    def rule(self, row, columns):
        ttk.Frame(self.body, height=1, style="Divider.TFrame").grid(
            row=row, column=0, columnspan=columns, sticky="ew")

    def detail(self, row, columns, text):
        label = ttk.Label(self.body, text=text, style="Rail.TLabel", padding=(24, 6, 8, 8), anchor="w")
        label.grid(row=row, column=0, columnspan=columns, sticky="ew")
        label.bind("<Configure>", lambda event: label.configure(wraplength=max(1, event.width - 32)))

    def summary(self, row, values, styles, key, expanded, toggle):
        def change(opened):
            if expanded != opened:
                toggle(key)
            return "break"

        for col, (value, style) in enumerate(zip(values, styles)):
            if col == 0:
                mark = "⌄" if expanded else "›"
                cell = ttk.Button(self.body, text=f"{mark}  {value}", width=0, style=style,
                                  command=lambda: toggle(key))
                cell.row_key = key
                cell.bind("<Return>", lambda _: change(not expanded))
                cell.bind("<Right>", lambda _: change(True))
                cell.bind("<Left>", lambda _: change(False))
            else:
                cell = ttk.Label(self.body, text=value, style=style, anchor="w", padding=(5, 4))
                cell.bind("<Button-1>", lambda _: toggle(key))
            if self.body.columnconfigure(col, "weight"):
                cell.configure(width=1)
                describe(cell, value)
            cell.state(["alternate"] if expanded else ["!alternate"])
            cell.grid(row=row, column=col, sticky="nsew")

    def scroll(self, event):
        if str(event.widget).startswith(str(self.body)) or event.widget == self.canvas:
            self.canvas.yview_scroll(-1 if event.num == 4 else 1, "units")

    def clear(self):
        self.scroll_at = self.canvas.yview()[0]
        # A combobox popup can own focus without a Python widget wrapper.
        focus = str(self.tk.call("focus", "-displayof", self))
        self.old_focus = None
        for row in range(self.body.grid_size()[1]):
            self.body.rowconfigure(row, minsize=0)
        for child in self.body.winfo_children():
            if str(child) == focus:
                self.old_focus = getattr(child, "row_key", None)
            child.destroy()

    def restore(self):
        self.body.update_idletasks()
        self.canvas.yview_moveto(self.scroll_at)
        if self.old_focus is not None:
            for child in self.body.winfo_children():
                if getattr(child, "row_key", None) == self.old_focus:
                    child.focus_set()
                    break


class Desktop:
    def __init__(self, root):
        self.root = root
        root.title("LANDesk · 局域网远控")
        scale = max(
            1.0, root.winfo_fpixels("1i") / 96, font.nametofont("TkDefaultFont").metrics("linespace") / 20
        )
        root.geometry(f"{round(780*scale)}x{round(500*scale)}")
        root.minsize(round(700 * scale), round(400 * scale))
        self.events = queue.Queue()
        self.frames = queue.Queue(maxsize=1)
        self.host = self.client = self.viewer = self.control = None
        self.want_share = self.closing = self.accepted_host = False
        self.status = tk.StringVar(value="就绪")
        self.address = tk.StringVar()
        self.expanded = set()
        self.expanded_devices = set()
        self.retry_target = None
        self.snapshot = {}
        self.style = ttk.Style(root)
        self.system_background = self.style.lookup("TFrame", "background") or root.cget("background")
        self.style.theme_use("clam")
        self.body_font = font.nametofont("TkDefaultFont")
        self.value_font = self.body_font.copy()
        self.value_font.configure(weight="bold")
        self.host_font = self.value_font.copy()
        size = self.host_font.cget("size")
        self.host_font.configure(size=size + (3 if size > 0 else -3))
        self.row_height = round(36 * scale)
        self.tab_images = [tk.PhotoImage(master=root, width=3, height=3) for _ in range(2)]
        self.style.element_create("TabLine", "image", self.tab_images[0],
                                  ("selected", self.tab_images[1]), border=(0, 0, 0, 2), sticky="nsew")
        self.style.layout("TNotebook.Tab", [("TabLine", {"sticky": "nsew", "children": [
            ("Notebook.padding", {"sticky": "nsew", "children": [
                ("Notebook.focus", {"sticky": "nsew", "children": [("Notebook.label", {"sticky": ""})]})
            ]})
        ]})])
        self.share_state = tk.StringVar(value="共享已关闭")
        self.preference = None
        self.gtk_theme = os.environ.get("GTK_THEME", "")
        self.appearance_monitor = None
        self.watch_appearance()
        root.columnconfigure(1, weight=1)
        root.rowconfigure(0, weight=1)
        left = ttk.Frame(root, style="Rail.TFrame", padding=(12, 16), width=round(170 * scale))
        left.grid(row=0, column=0, sticky="nsew")
        left.pack_propagate(False)

        def side_label(text, style="Rail.TLabel"):
            label = ttk.Label(left, text=text, style=style, anchor="w", wraplength=round(155 * scale))
            label.pack(fill="x")
            label.bind("<Configure>", lambda event: label.configure(wraplength=max(1, event.width - 4)))

        side_label("本机名称")
        side_label(socket.gethostname(), "Host.Rail.TLabel")
        ttk.Frame(left, height=1, style="Divider.TFrame").pack(fill="x", pady=12)
        side_label("本机 IP")
        self.interfaces = ttk.Combobox(left, textvariable=self.address, state="readonly", width=15)
        self.interfaces.pack(fill="x", pady=(3, 12))
        side_label("连接码")
        self.code = tk.StringVar()
        ttk.Label(left, textvariable=self.code, style="Value.Rail.TLabel").pack(anchor="w")
        self.read_code()
        ttk.Label(left, text="共享状态", style="Rail.TLabel").pack(anchor="w", pady=(14, 0))
        self.state_label = ttk.Label(left, textvariable=self.share_state, style="Value.Rail.TLabel")
        self.state_label.pack(anchor="w", pady=(2, 0))
        self.share_button = ttk.Button(left, text="开启共享", command=self.toggle_share, style="Side.TButton")
        self.share_button.pack(anchor="w", pady=(7, 1))
        ttk.Button(left, text="刷新连接码", command=lambda: self.read_code(True), style="Side.TButton").pack(
            anchor="w"
        )
        right = ttk.Frame(root, padding=(14, 14, 14, 0))
        right.grid(row=0, column=1, sticky="nsew")
        connect = ttk.Frame(right)
        connect.pack(fill="x", pady=(0, 12))
        self.target = Entry(connect, "IP 或域名")
        self.target.pack(side="left", expand=True, fill="x", ipady=3)
        ttk.Button(connect, text="连接", width=5, style="Primary.TButton", command=self.connect).pack(
            side="right", fill="y", padx=(8, 0)
        )
        self.target.bind("<Return>", lambda _: self.connect())
        self.tabs = ttk.Notebook(right)
        self.tabs.pack(fill="both", expand=True)
        self.devices = Rows(self.tabs)
        self.sessions = Rows(self.tabs)
        self.tabs.add(self.devices, text="全部设备")
        self.tabs.add(self.sessions, text="最近连接")
        self.reload = ttk.Button(right, text="刷新", command=self.refresh, style="Link.TButton")
        self.tabs.bind("<<NotebookTabChanged>>", self.tab_changed)
        version = subprocess.check_output([LANDESK, "--version"], text=True).split()[-1]
        ttk.Label(root, text="v" + version, style="Rail.TLabel", padding=(14, 6)).grid(
            row=2, column=0, sticky="nsew"
        )
        ttk.Frame(root, height=1, style="Divider.TFrame").grid(row=1, column=0, columnspan=2, sticky="ew")
        status_line = ttk.Label(root, textvariable=self.status, width=1, padding=(14, 6))
        status_line.grid(row=2, column=1, sticky="ew")
        ttk.Frame(root, width=1, style="Divider.TFrame").grid(row=0, column=0, rowspan=3, sticky="nse")
        describe(status_line, self.status.get)
        root.bind(
            "<Configure>",
            lambda e: (
                left.configure(width=round(scale * (164 if e.width < 740 * scale else 170 if e.width < 860 * scale else 192)))
                if e.widget == root
                else None
            ),
        )
        self.theme(self.preference)
        root.protocol("WM_DELETE_WINDOW", self.close)
        self.refresh()
        root.after(40, self.poll)

    def watch_appearance(self):
        if not shutil.which("gsettings"):
            return
        schema = "org.gnome.desktop.interface"
        try:
            setting = subprocess.run(
                ["gsettings", "get", schema, "color-scheme"], capture_output=True, text=True
            )
            if setting.returncode:
                return
            self.preference = self.color_preference(setting.stdout)
            gtk = subprocess.run(["gsettings", "get", schema, "gtk-theme"], capture_output=True, text=True)
            if gtk.returncode == 0:
                self.gtk_theme = gtk.stdout.strip()
            monitor = subprocess.Popen(
                ["gsettings", "monitor", schema], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True
            )
        except OSError:
            return
        self.appearance_monitor = monitor

        def watch():
            with monitor.stdout:
                for change in monitor.stdout:
                    key, _, value = change.partition(":")
                    if key in ("gtk-theme", "color-scheme"):
                        self.events.put((monitor, {"event": "theme", "key": key, "value": value.strip()}))

        threading.Thread(target=watch, daemon=True).start()

    @staticmethod
    def color_preference(value):
        return {"prefer-dark": True, "prefer-light": False}.get(value.strip().strip("'"))

    def theme(self, dark):
        if dark is None:
            dark = (
                "dark" in self.gtk_theme.lower()
                or sum(self.root.winfo_rgb(self.system_background)) < 3 * 32768
            )
        bg, side, ink, muted, edge, action, button = (
            ("#2b2420", "#231c18", "#fbefe6", "#cdb9aa", "#58493f", "#ffac76", "#a94311")
            if dark
            else ("#fffaf5", "#fff1e4", "#30251e", "#705c50", "#e4d4c7", "#aa400b", "#aa400b")
        )
        hover = "#503524" if dark else "#ffe5ce"
        green = "#9bdcb8" if dark else "#21674d"
        field = "#342b25" if dark else "#ffffff"
        if "highcontrast" in self.gtk_theme.lower():
            bg, ink = (
                ("black", "white") if dark or "inverse" in self.gtk_theme.lower() else ("white", "black")
            )
            side, muted, edge, action, button = bg, ink, ink, ink, "#aa400b"
            hover, field, green = bg, bg, ink
        st = self.style
        st.configure(".", background=bg, foreground=ink, fieldbackground=bg, bordercolor=edge)
        st.configure("TButton", lightcolor=bg, darkcolor=bg, focuscolor=action)
        st.map("TButton", background=[("pressed", hover), ("active", hover)],
               foreground=[("disabled", muted)], bordercolor=[("focus", action)])
        st.configure("Rail.TFrame", background=side)
        st.configure("Rail.TLabel", background=side, foreground=muted)
        st.configure("Host.Rail.TLabel", font=self.host_font, foreground=ink)
        st.configure("Value.Rail.TLabel", foreground=ink)
        st.configure("HostState.Rail.TLabel", foreground=green)
        st.configure("Name.TLabel", font=self.value_font)
        st.configure("Muted.TLabel", foreground=muted)
        st.configure("Divider.TFrame", background=edge)
        for image, rule in zip(self.tab_images, (edge, action)):
            image.put(bg, to=(0, 0, 3, 3))
            image.put(rule, to=(0, 2 if rule == edge else 1, 3, 3))
        st.configure("Hint.TEntry", foreground=muted)
        st.configure("TEntry", insertcolor=ink, padding=(7, 4), fieldbackground=field,
                     lightcolor=field, darkcolor=field)
        st.map("TEntry", bordercolor=[("focus", action)], lightcolor=[("focus", field)],
               darkcolor=[("focus", field)])
        st.configure("TNotebook", borderwidth=0, bordercolor=bg, lightcolor=bg, darkcolor=bg)
        st.configure("Vertical.TScrollbar", background=side, troughcolor=bg, arrowcolor=muted, bordercolor=bg)
        st.configure("TNotebook.Tab", bordercolor=bg, lightcolor=bg, darkcolor=bg)
        st.configure("TNotebook.Tab", padding=(10, 6), foreground=muted)
        st.map("TNotebook.Tab", foreground=[("selected", action)], background=[("selected", bg)])
        for name, color in (("Link.TButton", bg), ("Side.TButton", side), ("Primary.TButton", button)):
            st.configure(
                name,
                background=color,
                foreground="white" if name.startswith("Primary") else action,
                padding=(8, 5),
                borderwidth=0, relief="flat", width=0, focuscolor=action if color != button else "white",
            )
            st.map(
                name,
                background=[("disabled", bg), ("active", button if name.startswith("Primary") else hover)],
                foreground=[("disabled", muted)],
            )
        st.configure("Record.TButton", anchor="w", padding=(3, 4), borderwidth=0, relief="flat",
                     background=bg, foreground=ink, font=self.value_font, focuscolor=action)
        for name, color in (("Record.TButton", ink), ("Outbound.Record.TButton", action),
                            ("Inbound.Record.TButton", green)):
            st.configure(name, foreground=color)
            st.map(name, background=[("active", hover), ("alternate", side)])
        for name in ("Muted.TLabel", "Name.TLabel", "Link.TButton"):
            st.map(name, background=[("active", hover), ("alternate", side)])
        st.configure("TCombobox", arrowcolor=action, background=side, lightcolor=side, darkcolor=side,
                     padding=(3, 4))
        st.map("TCombobox", fieldbackground=[("readonly", side)], foreground=[("readonly", ink)],
               selectbackground=[("readonly", side)], selectforeground=[("readonly", ink)],
               bordercolor=[("focus", action)], arrowcolor=[("active", action)])
        self.root.configure(background=bg)
        # The X11 combobox popup is a Tk listbox outside the ttk style system.
        popup = self.root.tk.call("ttk::combobox::PopdownWindow", self.interfaces)
        self.root.tk.call(f"{popup}.f.l", "configure", "-background", bg, "-foreground", ink,
                          "-selectbackground", hover, "-selectforeground", ink)
        self.root.option_add("*Toplevel.background", bg)
        self.root.option_add("*Dialog.background", bg)
        for window in self.root.winfo_children():
            if isinstance(window, tk.Toplevel):
                window.configure(background=bg)
                if isinstance(window, PasswordDialog):
                    window.content.configure(background=bg)
        for rows in (self.devices, self.sessions):
            rows.canvas.configure(background=bg)

    def tab_changed(self, _):
        if self.tabs.index("current") == 0:
            self.reload.place(in_=self.tabs, relx=1, y=0, anchor="ne")
        else:
            self.reload.place_forget()
        self.refresh()

    def read_code(self, refresh=False):
        try:
            action = "--pc-refresh-code" if refresh else "--pc-code"
            self.code.set(subprocess.check_output([LANDESK, action], text=True).strip())
        except (OSError, subprocess.CalledProcessError) as e:
            self.status.set(str(e))

    def refresh(self):
        try:
            self.snapshot = json.loads(subprocess.check_output([LANDESK, "--pc-data"], text=True))
        except (OSError, ValueError, subprocess.CalledProcessError) as e:
            self.status.set(str(e))
            return
        ips = self.snapshot["IPs"]
        self.interfaces.configure(values=ips)
        if self.address.get() not in ips:
            self.address.set(ips[0] if ips else "")
        self.expanded_devices.intersection_update(d["Target"] for d in self.snapshot.get("Devices") or [])
        self.show_devices()
        self.show_sessions()

    def show_devices(self):
        table = self.devices
        table.clear()
        body = table.body
        body.columnconfigure(0, weight=1)
        devices = self.snapshot.get("Devices") or []
        if not devices:
            ttk.Label(body, text="尚无已保存设备", style="Muted.TLabel", padding=6).grid(row=0, sticky="w")
        for i, device in enumerate(devices):
            row = i * 3
            target = device["Target"]
            expanded = target in self.expanded_devices
            body.rowconfigure(row, minsize=self.row_height)
            table.summary(row, (device.get("Name") or target, device.get("System") or "—", date(device.get("Last"))),
                          ("Record.TButton", "Muted.TLabel", "Muted.TLabel"), target, expanded, self.expand_device)
            for col, (label, action) in enumerate((("连接", self.connect), ("解绑", self.forget)), 3):
                button = ttk.Button(body, text=label, style="Link.TButton", width=4,
                                    command=lambda t=target, f=action: f(t))
                button.row_key = (target, label)
                button.state(["alternate"] if expanded else ["!alternate"])
                button.grid(row=row, column=col, sticky="nsew")
            if expanded:
                table.detail(row + 1, 5, f"设备地址  {target}")
            table.rule(row + 2, 5)
        table.restore()

    def expand_device(self, target):
        self.expanded_devices.symmetric_difference_update({target})
        self.show_devices()

    def show_sessions(self):
        table = self.sessions
        table.clear()
        body = table.body
        body.columnconfigure(1, weight=1)
        sessions = self.snapshot.get("Sessions") or []
        if not sessions:
            ttk.Label(body, text="暂无连接记录", style="Muted.TLabel", padding=8).grid(row=0, columnspan=5, sticky="w")
        limit = self.body_font.measure("255.255.255.255")
        for i, session in enumerate(sessions):
            key = (session["Start"], session["Target"], session["Role"])
            outgoing = session["Role"] == "out"
            role = "↗ 控制" if outgoing else "↙ 被控"
            expanded = key in self.expanded
            row = i * 3
            body.rowconfigure(row, minsize=self.row_height)
            ip = session["IP"]
            short_ip = ip
            if self.body_font.measure(ip) > limit:
                short_ip = ip[:15]
                while short_ip and self.body_font.measure(short_ip + "…") > limit:
                    short_ip = short_ip[:-1]
                short_ip += "…"
            values = (role, session.get("Name") or session["Target"], short_ip, date(session["Start"]), span(session))
            direction = "Outbound.Record.TButton" if outgoing else "Inbound.Record.TButton"
            table.summary(row, values, (direction, "Name.TLabel", "Muted.TLabel", "Muted.TLabel", "Muted.TLabel"),
                          key, expanded, self.expand)
            if expanded:
                end = "进行中" if session.get("Active") else date(session["End"]) if session.get("End") else "未记录"
                address = "设备地址  " + session["Target"]
                if ip and ip != session["Target"]:
                    address += "    IP  " + ip
                table.detail(row + 1, 5, f"{address}    系统  {session.get('System') or '未知'}    结束时间  {end}")
            table.rule(row + 2, 5)
        table.restore()

    def expand(self, key):
        self.expanded.symmetric_difference_update({key})
        self.show_sessions()

    def forget(self, target):
        if messagebox.askyesno("解绑设备", f"解除与 {target} 的绑定？", parent=self.root):
            result = subprocess.run([LANDESK, "--pc-forget", target], capture_output=True, text=True)
            if result.returncode:
                self.status.set(result.stderr.strip())
            self.refresh()

    def worker(self, args, video=False):
        p = subprocess.Popen([LANDESK, *args], stdin=subprocess.PIPE, stderr=subprocess.PIPE,
                             stdout=subprocess.PIPE if video else subprocess.DEVNULL)
        def read_events():
            for line in p.stderr:
                text = line.decode("utf-8", "replace").strip()
                try:
                    event = json.loads(text)
                except ValueError:
                    event = {"event": "error", "text": text}
                self.events.put((p, event))
            self.events.put((p, {"event": "done", "code": p.wait()}))
        threading.Thread(target=read_events, daemon=True).start()
        return p

    def send(self, p, text):
        try:
            p.stdin.write((text + "\n").encode())
            p.stdin.flush()
        except (OSError, ValueError):
            pass

    def toggle_share(self):
        if self.host:
            self.want_share = False
            self.stop_host()
        elif self.address.get():
            self.want_share = True
            self.accepted_host = False
            self.host = self.worker(["--pc-host", self.address.get()])
            self.share_button.configure(text="停止共享")

    def stop_host(self):
        if self.host and not self.host.stdin.closed:
            self.host.stdin.close()
            self.host.terminate()

    def connect(self, target=None):
        if self.client:
            self.status.set("已有控制会话")
            return
        address = (target or self.target.value()).strip()
        if not address:
            self.target.focus_set()
            self.status.set("请输入 IP 或域名")
            return
        try:
            info = subprocess.run([LANDESK, "--pc-target", address], capture_output=True, text=True, check=True)
            info = json.loads(info.stdout)
        except subprocess.CalledProcessError as err:
            self.status.set(err.stderr.strip())
            return
        except (OSError, ValueError) as err:
            self.status.set(str(err))
            return
        try_saved = info["Cached"]
        target = info["Target"]
        self.target.set(target)
        name = next((d["Name"] for d in self.snapshot.get("Devices") or [] if d["Target"] == target and d.get("Name")), "")
        peer = f"{name} · {target}" if name and name != target else target
        password = "" if try_saved else PasswordDialog(self.root, peer).result
        if password is None or self.closing:
            return
        self.retry_target = (target, peer) if not password else None
        self.start_client(target, password)

    def start_client(self, target, password):
        p = self.worker(["--pc-view", target], video=True)
        self.client = p
        self.send(p, json.dumps(password, ensure_ascii=False))
        self.status.set("正在连接…")

    def stop_client(self):
        if self.client and not self.client.stdin.closed:
            self.send(self.client, '{"Type":"disconnect"}')
            self.client.stdin.close()
            self.client.terminate()

    def open_viewer(self, p, info):
        self.viewer = tk.Toplevel(self.root)
        self.viewer.title("landesk · " + info["text"])
        self.viewer.protocol("WM_DELETE_WINDOW", self.stop_client)
        ttk.Button(self.viewer, text="断开连接", command=self.stop_client).pack(anchor="e")
        screen = tk.Canvas(self.viewer, width=800, height=450, highlightthickness=0, bg="black")
        screen.pack()
        self.screen, self.frame_id = screen, screen.create_image(0, 0, anchor="nw")
        screen.focus_set()
        def pointer(e, mask):
            x = min(799, max(0, e.x)) * (info["width"] - 1) // 799
            y = min(449, max(0, e.y)) * (info["height"] - 1) // 449
            self.send(p, json.dumps(dict(Type="mouse", Mask=mask, X=x, Y=y)))
        for binding, mask in (("<Motion>",0),("<ButtonPress-1>",9),("<ButtonRelease-1>",10),
                              ("<ButtonPress-3>",17),("<ButtonRelease-3>",18)):
            screen.bind(binding, lambda e, m=mask: pointer(e, m))
        for binding, delta in (("<Button-4>",1),("<Button-5>",-1)):
            screen.bind(binding, lambda _, d=delta: self.send(p, json.dumps(dict(Type="mouse", Mask=3, Y=d))))
        def key(e):
            keys = {"BackSpace":2, "Down":6, "Return":27, "Escape":8, "Left":22,
                    "Right":28, "Tab":31, "Up":32}
            if e.keysym in keys:
                self.send(p, json.dumps(dict(Type="key", Key=keys[e.keysym])))
            elif e.char and e.char.isprintable():
                self.send(p, json.dumps(dict(Type="text", Text=e.char)))
        screen.bind("<KeyPress>", key)
        threading.Thread(target=self.decode, args=(p,), daemon=True).start()

    def decode(self, p):
        try:
            with subprocess.Popen(["ffmpeg", "-loglevel", "error", "-f", "ivf", "-i", "pipe:0", "-vf",
                                   "scale=800:450", "-f", "rawvideo", "-pix_fmt", "rgb24", "pipe:1"],
                                  stdin=p.stdout, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL) as decoder:
                while True:
                    frame = decoder.stdout.read(800*450*3)
                    if len(frame) != 800*450*3:
                        break
                    try:
                        self.frames.put_nowait((p, frame))
                    except queue.Full:
                        pass
                if decoder.wait() and p.poll() is None:
                    self.events.put((p, {"event":"error","text":"远程画面解码失败"}))
        except OSError as err:
            self.events.put((p, {"event":"error","text":str(err)}))
        finally:
            if p.poll() is None:
                p.terminate()

    def poll(self):
        while not self.events.empty():
            p, event = self.events.get()
            if p is self.appearance_monitor and event["event"] == "theme":
                if event["key"] == "gtk-theme":
                    self.gtk_theme = event["value"]
                else:
                    self.preference = self.color_preference(event["value"])
                self.theme(self.preference)
                continue
            if p not in (self.host, self.client):
                continue
            kind, text = event["event"], event.get("text", "")
            if kind == "connected":
                self.accepted_host = True
                self.status.set("正在被控制 · " + text)
                self.control = tk.Toplevel(self.root)
                self.control.title("LANDesk 共享")
                ttk.Label(self.control, text=text, padding=8).pack()
                ttk.Button(self.control, text="断开控制", command=self.stop_host).pack(pady=5)
                self.control.protocol("WM_DELETE_WINDOW", self.stop_host)
                self.refresh()
            elif kind == "view":
                self.status.set("正在控制 · " + text)
                self.open_viewer(p, event)
                self.refresh()
            elif kind == "done":
                if p == self.host:
                    if self.control:
                        self.control.destroy()
                        self.control = None
                    self.host = None
                    self.state_label.configure(style="Value.Rail.TLabel")
                    self.share_state.set("共享已关闭")
                    self.share_button.configure(text="开启共享")
                    if self.accepted_host and self.want_share and not self.closing:
                        self.toggle_share()
                else:
                    self.client = None
                    retry, self.retry_target = self.retry_target, None
                    if event.get("code") == 3 and retry and not self.closing:
                        target, peer = retry
                        password = PasswordDialog(self.root, peer, changed=True).result
                        if password and not self.closing:
                            self.start_client(target, password)
                    if self.viewer:
                        self.viewer.destroy()
                        self.viewer = None
                if event.get("code") == 0:
                    if self.client and self.viewer:
                        self.status.set("正在控制远端设备")
                    elif self.host and self.control:
                        self.status.set("正在被控制")
                    else:
                        self.status.set("会话已结束")
                self.refresh()
            elif kind == "code":
                self.code.set(text)
            elif kind == "listening":
                if self.control:
                    self.control.destroy()
                    self.control = None
                self.state_label.configure(style="HostState.Rail.TLabel")
                self.share_state.set("X11 共享已开启")
                self.status.set("等待连接 · " + text)
            else:
                self.status.set(text)
        if not self.frames.empty():
            p, data = self.frames.get()
            if p == self.client and self.viewer:
                self.image = tk.PhotoImage(data=b"P6\n800 450\n255\n"+data, format="PPM")
                self.screen.itemconfigure(self.frame_id, image=self.image)
        if self.closing and not self.host and not self.client:
            self.root.destroy()
        else:
            self.root.after(30, self.poll)

    def close(self):
        if self.appearance_monitor and self.appearance_monitor.poll() is None:
            self.appearance_monitor.terminate()
        self.closing = True
        self.want_share = False
        self.stop_host()
        self.stop_client()


if __name__ == "__main__":
    window = tk.Tk()
    Desktop(window)
    window.mainloop()
