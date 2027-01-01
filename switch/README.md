# NXKit Companion

The companion runs on a homebrew-enabled Switch. It provides the installed-title
catalog and streams packages from NXKit on the desktop over USB or the local
network.

## Desktop preview

Run `just companion-preview` from the repo root. This builds the same Borealis
views and transfer formatting as the Switch app, with simulated data and no
USB, network or SD card access. Install Git, Make, CMake, Ninja, a C++17 compiler,
SDL2 development files and an OpenGL 3 driver. Both builds fetch the
[pinned Borealis source](https://github.com/xfangfang/borealis) into
`switch/build/borealis` on first use.

```sh
just companion-preview
just companion-preview install --light
just companion-preview long
just companion-preview --help
```

Use the arrow keys and Enter to select a row, Escape to go back, and X or Y
for the connection shortcuts. Mouse clicks work on rows and footer actions.
Press **N** or **P** to cycle through sample screens and **T** to switch themes.
The address scene stands in for the Switch keyboard. Use the screen names
from `--help` to start directly on a specific state.

Edit `source/ui.cpp` for layout, `source/screens.cpp` for transfer values or
`preview/main.cpp` for sample data. Close the preview and rerun the command
for an incremental rebuild. Run `just test-companion-ui` to check controller
and touch input. With an SDL offscreen driver and OpenGL, use these commands
to run the tests and capture a frame without opening a window.

```sh
SDL_VIDEODRIVER=offscreen just test-companion-ui
SDL_VIDEODRIVER=offscreen just companion-preview home --capture /tmp/nxkit.ppm
```

## Build

Run `just companion` from the repo root with Docker running. It builds
`switch/nxkit-companion.nro` and copies it into the Go build. The `just run`,
`just build`, and packaging recipes embed the NRO when that copy is present.
With a local devkitPro setup, `make -C switch` builds the NRO directly and
requires CMake, Ninja, libnx, Switch GLFW, Mesa, curl, zlib and zstd.
The Docker build uses the same CMake target with networking disabled.

Both headers use the generated [desktop app icon](../go/resources/nxkit-icon-subtle-256.png).
The Homebrew Menu uses the 256 × 256 JPEG in `icon.jpg`.

Run `just test-companion` with a C++17 compiler to test firmware parsing and
rollback failure handling on the desktop.

## Connect and use

Open **Tools** in NXKit on the computer and choose **Connect Switch**. For first-time setup, choose **Save Companion…** and save
`nxkit-companion.nro` in the SD card's `switch` folder. Open NXKit Companion
from the Homebrew Menu on the Switch. All four desktop tools share the connection.

### Inject an RCM payload from this Switch

Put a `.bin` payload at `atmosphere/reboot_payload.bin` or in
`bootloader/payloads` on the host Switch's SD card. Open Companion and choose
**Inject RCM payload**. Select a file, connect another Switch in RCM with a USB
host cable, and check that Switch's screen after the trigger. The picker reads
the host Switch's SD card each time it opens. This feature is for an unpatched
RCM target and does not require the desktop app.

- **USB** Select **USB** in NXKit, connect a data cable, choose **Connect USB**, and press
  **Y** in the companion. USB uses the cable for the entire session and needs
  neither a network nor a pairing code.
- **Wi-Fi** Select **Wi-Fi**, choose the computer's local IP, and select **Start Wi-Fi pairing**.
  Press **A** in the companion to find NXKit over mDNS. Enter the four-digit
  code the first time you pair with a computer. The companion saves a separate
  credential on the SD card for future sessions. Press **X** to enter `hostname:port` or
  `ip:port` manually. The companion pre-fills this field with the address from the
  last successful Wi-Fi connection. If the desktop address changes, edit the
  address or press **A** to discover it again.

With Companion 1.21 and an updated desktop app, press **B** while idle on
the Switch or choose **Details → Disconnect** on the computer to end the session on
both devices. Over USB and Wi-Fi, the Switch normally checks for a desktop
disconnect every half second. During a cancellable transfer, press **B** to open
the cancellation prompt, then **A** to cancel or **B** to continue.

### Update Companion

When NXKit includes a newer version, **Update companion** appears beside the
connected version in every Switch tool. Confirm the version to send over USB
or Wi-Fi. The Switch verifies the file before replacing its NRO. Close and
reopen Companion from Homebrew Menu to finish. If the versions already match,
**Details** offers the option to reinstall. This menu also includes **Copy
diagnostics** and the system version.

### Manage installed titles

Use **Browse installed titles** to view each title's HOME Menu icon and see its
base software, updates, and DLC. With Companion 1.9 or later, select a title and
choose **Delete title** to remove all of its installed software, updates, and DLC.
Save data is kept. NXKit refreshes the catalog after the Switch reports the result.

### Remove only the latest game update

With Companion 1.23 or later, close all games, open the companion from Album,
and export a backup in **Save backups**. Older game versions may be unable to
read newer saves.

1. Open **Browse installed titles** and select the game.
2. Check the version shown beside **Remove update…**. NXKit keeps the highest
   remaining installed update, or the base game if there is no other update.
   If you need an older patch that is missing, install your compatible package
   in **Install titles** first, then refresh the list and check the versions.
3. Choose **Remove update…** and confirm both versions. **Delete title…** is
   a separate action that removes the whole game.

NXKit checks both storage locations and verifies the remaining files. It updates
the HOME Menu record, sets the required game version to the remaining version
and refreshes the cached title information. Keep the console powered on.

If the final launch check fails, choose **Restore update** to undo the removal
or **Finish removal** to keep the older version. The game may still ask for an
update. Pressing **B** on the Switch, losing the connection during the prompt,
or waiting two minutes without choosing makes NXKit attempt to restore the update.
Companion 1.22 always tries to restore on a failed check.

NXKit retains the files until the check passes or you choose **Finish removal**.
It only cleans up unreferenced files from that update. If a required record
change fails, it attempts to restore the records and keeps the files. Saves,
tickets and DLC are left in place.

### Reset the required game version

If the Switch still asks for a game update, select the game in **Browse installed
titles** and choose **Reset required version…**. Check the version and confirm.
Companion 1.23 matches the requirement to the highest installed game update,
or to the base version if no update is installed. This action leaves all files
and saves in place. It cannot reinstall an older update or change the game's
system firmware requirement.

Use **Copy diagnostics** during the same connection to recover a dismissed result.
The session log includes the previous, requested and resulting versions when
available, along with any launch check error.

### Install titles

1. In **Install titles**, choose **Add files…** or drop one or more NSP, NSZ,
   XCI or XCZ files. For a split package, select just the first part. You can
   prepare the list before connecting.
2. Check the order. Use **Up** to move a file earlier and **Remove** to take
   it out of the list. Put a base game before its updates.
3. Choose the storage destination and select **Install**. NXKit installs each
   file in order. **Queue more…** appends files to an ongoing installation.
   **Transfer details** shows the current file, speed and storage measurements.

Companion 1.8 and later check available space before each file. The estimate
applies to the next file and accounts for decompressed content. If a file
won't fit, change the destination or free space. A failed or canceled install
pauses the list. Check the result, then retry the file or remove it and start
the remaining files. Completed files leave the list automatically. The list
is kept in memory until you close NXKit.

**Inspect package** shows the minimum Horizon version for readable games and
updates. If a package requires newer firmware, **Install titles** shows both
versions. Choose **Install anyway** to proceed or **Cancel** to stop. The game
may still require a system update to launch.

Companion 1.22 checks the package again before installing game content or
importing tickets. If the desktop could not read encrypted metadata or the
requirement differs from the one you confirmed, NXKit asks for confirmation
at that point. Canceling removes provisional metadata files. With an older
desktop, confirm on the Switch instead.

### Save backups

In **Save backups**, use Companion 1.14 or later and close any running game.
**Export all** saves every title for all users and includes shared device saves.
Choose a user or **Shared device saves** to narrow the export, and choose a title
to export just that game's saves. The desktop stores the result in one
`.nxksave` file. Saves remain listed after their games are uninstalled.

To import a backup, choose **Choose backup**, then **Restore saves**. NXKit
verifies the archive before offering the restore. By default, account saves go
back to the original users and device saves go back to shared storage. If the
archive contains account saves from one user, you can select a different user on
the connected Switch. All original users must exist when restoring a multi-user
backup. Restore replaces the affected saves and commits them one at a time. If a
bulk restore stops early, NXKit reports how many saves were already restored.
Install the game on the target Switch if NXKit needs to create a missing save.
The tool handles account and shared game saves in the NXKit backup format.

### SD card

In **SD Card**, Companion 1.20 or later lets you browse the SD card over USB or
Wi-Fi. Start in `/switch`, select a folder to open it, or use **Up** to move to
its parent. Select a file and choose **Copy to computer** to save a local copy,
or choose **Delete file** and confirm to permanently remove it from the card.

To copy to the SD card, choose or drop a local file or folder and select **Copy
file** or **Copy folder**. The current SD folder is the destination. Use **Enter
path** to enter an existing or new folder path. Older companions use **Choose SD
folder** for the destination. Folder uploads require Companion 1.15 or later and
keep the folder name and its contents. With Companion 1.19 or later, select
**Overwrite existing file** to replace a file with the same name. NXKit keeps the
original file in place while receiving the new copy. To resend a folder with the
same name, choose another SD folder or rename the local folder.

For a FAT32 split folder containing `00`, `01`, and the remaining numbered parts,
select **Set archive bit for numbered parts** if you want Horizon to recognize
the copied folder as one file.

Companion 1.16 fetches the next Wi-Fi range while writing the current one to the
SD card. **Transfer** measures incoming bytes as they arrive, while **SD write**
measures how fast the companion writes the copy.
Companion 1.17 adjusts the size of Wi-Fi copy requests to the measured transfer
rate and reports time spent waiting for data in **Copy diagnostics**.
Companion 1.18 can fetch two Wi-Fi ranges at once for large copies. The copy
diagnostics report how many range readers were used.

### Connection troubleshooting

If the companion stays at **Detached** with a USB-C to USB-C cable, try a
data-capable USB-A to USB-C cable. Use a USB-A adapter or hub if the computer
only has USB-C ports. A cable can work in Hekate and still fail to establish
a data connection in Horizon, as [reported for Atmosphère's USB File Transfer](https://github.com/Atmosphere-NX/Atmosphere/issues/2357).

On Windows, if libusb cannot open the device, use [Zadig](https://zadig.akeo.ie/)
to select WinUSB for the **NXKit Companion** interface while USB mode is active.

On Linux, `libusb: bad access [code -3]` means NXKit lacks permission to open
the companion's USB device. On desktops with systemd-logind, choose **Set up udev**
in the USB permission dialog and approve the desktop authentication prompt.
NXKit installs a rule for `057e:3000`, reloads udev and requests a device update.
If you closed the dialog, open **USB permissions…** to try again.

If pkexec or a desktop authentication agent is unavailable, run these commands
once to grant the active local user access:

```sh
sudo tee /etc/udev/rules.d/70-nxkit-companion.rules >/dev/null <<'EOF'
SUBSYSTEM=="usb", ENV{DEVTYPE}=="usb_device", ATTR{idVendor}=="057e", ATTR{idProduct}=="3000", TAG+="uaccess"
EOF
sudo udevadm control --reload-rules
```

Unplug and reconnect the Switch with USB mode active in NXKit Companion.
Leave the desktop USB session open. NXKit retries automatically.

The desktop serves only the package selected for the current job. The companion
requests byte ranges and processes them directly into Horizon content storage.
Both screens show the current phase, per-file and overall content progress,
transfer speed, elapsed time, and free space on the selected destination.
The overall bar counts the content referenced by the package metadata, including
content verified for reuse. The received byte count measures data streamed from
the desktop, which can differ from processed content bytes for compressed packages
and reinstalls. The desktop disables cancellation when the companion reaches
ticket import or commit.

On Switch system version 5.0.0 and later, the companion pauses Auto-Sleep while
checking packages, installing titles, transferring saves or files, and updating itself.
Normal Auto-Sleep behavior resumes when the operation ends.

## Device diagnostics

**Copy diagnostics** under **Tools → Connected Switch** copies the session timeline and
Horizon service result codes. Companion 1.10 reports install totals in seconds for
package fetches, Zstd decompression, AES-CTR re-encryption, content writes, and
SHA-256 updates on newly written content. Other time includes metadata and commit,
verification of reused content, and progress updates.
Companion 1.11 also reports the number of package range requests and content
writes. Its NCZ decoder writes up to 1 MiB at a time, and Wi-Fi installs can fetch
up to 4 MiB of sequential NCZ data per request.
Companion 1.12 fetches one range ahead during Wi-Fi installs, including
uncompressed packages. **Fetch** measures time spent making requests, including
time overlapped with other work. **Fetch wait** measures the time the installer
waits for data and is the value counted in the wall-clock total. Diagnostics
also report bytes received and written so runs can be compared on the same work.

Companion 1.24 renders the Borealis interface on the main thread. On Wi-Fi,
a worker publishes progress to the interface and reports it to the desktop
on a separate connection about twice per second. USB reports between transfers
on the shared cable. Speed and free space use one-second samples.

For a read-only terminal session, run
`cd go && go run ./cmd/switchprobe -listen <desktop-ip>` and pair as usual.
For USB, run `cd go && go run ./cmd/switchprobe -usb` and press **Y** in the
companion.
The probe prints the catalog on stdout and diagnostics on stderr.

For Wi-Fi, NXKit answers IPv4 mDNS queries for `_nxkit._tcp.local.` on the selected
interface while waiting to pair. Discovery shares only the hostname and
connection endpoint. The HTTP listener binds to the selected desktop address.
NXKit keeps a stable four-digit code for initial pairing and limits incorrect
attempts. After that the companion authenticates with a saved credential and
gets a fresh session token. The transport uses plain HTTP on a trusted LAN.
The companion polls for commands, sends title artwork on request, returns catalog
and job status, and fetches the active package using HTTP ranges. Disconnect or
close NXKit to end the connection.

USB uses the same session commands through a vendor-specific bulk interface,
with each request and response framed on the cable. The desktop opens no
network listener for USB sessions. The interface identifies as NXKit Companion
with class, subclass, and protocol `ff/4e/58` under the libnx homebrew device
ID `057e:3000`.

For the first console run, pair and compare the catalog with the HOME menu,
then stream a known-good NSP to SD. Confirm the visible and launchable result
before trying NSZ, XCI, XCZ, split packages, and a file larger than 4 GiB. Test
cancellation and a dropped connection with a disposable fixture before testing
an internal-storage install.
