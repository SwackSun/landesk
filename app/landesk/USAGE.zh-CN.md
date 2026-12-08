# LANDesk 局域网远程桌面

Windows、Ubuntu 与 CardputerZero 可以在同一局域网或已路由的私有网络中互相控制。双方均需安装 LANDesk。

## Windows x64

运行 MSI 并按 Windows 提示授权安装服务。在开始菜单打开 landesk，使用「更多」菜单管理共享服务或登录自启。「更多 → 关于 LANDesk」显示应用标签、Sciter 署名以及此版本的对应源码下载入口。安装目录包含 RustDesk、Tokio、Go、xxhash 和原生库的许可声明。

## Ubuntu amd64

在 Ubuntu 26.04 的 X11 桌面安装 RustDesk 1.5.3 或更高版本。开启 RustDesk 的 IP 直接访问，将本地后端端口设为 32108，并允许本机用户点击批准桌面访问。下载本版本的 DEB，在该文件所在目录执行 `sudo apt install ./文件名.deb`，然后从应用菜单打开 landesk。

## CardputerZero

在匹配的 CZLite 固件上从 CPZ Store 安装 landesk-cpz，或在下载目录执行 `opkg install ./文件名.ipk`。从设备菜单打开 LANDesk。选择 **Connect to PC** 可以输入对端地址或选择已保存设备。选择 LCD 或当前可用的 HDMI 输出。首次安装默认开启本机共享；**Stop sharing and disable boot** 可立即停止共享并关闭自启。升级保留已有的自启选择。

## 连接与重连

在被控端开启共享，在主控端输入对方界面显示的内网 IP 或域名。两端之间需要能访问共享端口 TCP 32107。首次配对输入被控端显示的六位连接码；Ubuntu 被控端还需在 RustDesk 窗口批准访问。配对成功后设备会保存对方身份，可从设备列表重连。解绑或任一设备更换身份后需重新配对。

## 许可证与鸣谢

Ubuntu 随包声明位于 `/usr/share/doc/landesk/`。Zero 的许可位于 `/usr/share/licenses/landesk-cpz/`，配对组件的声明位于 `/usr/share/doc/landesk-cpz/`。

We thank the RustDesk project and its contributors for making their remote desktop software open source.
