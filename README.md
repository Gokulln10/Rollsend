# Rollsend for Windows x64

Copy photos and videos to a Windows PC over your home network without installing a phone app. Use the QR code for browser uploads. For unmodified iPhone originals, use the [shared inbox](#import-iphone-originals-over-wi-fi).

## One-click Windows updates

In an existing Windows clone, run `git pull --ff-only` once to get the current [Update-and-Run.bat](Update-and-Run.bat). Close the old Rollsend console and double-click the batch file. It uses Windows PowerShell to download the latest public release and check its SHA-256 checksum before installing. No GitHub sign-in, GitHub CLI or Go installation is required.

The updater replaces `Rollsend.exe`, `NOTICE.txt` and `START-HERE.txt` beside the batch file, then starts Rollsend. For example, if you cloned into `D:\Projects\Rollsend`, your executable is `D:\Projects\Rollsend\Rollsend.exe`. Git ignores all three files. Your photos stay in your chosen backup folder.

Run `.\Update-and-Run.bat --download-only` to update without launching. Updates require internet access. To run offline, open `Rollsend.exe` directly.

## Download without Git

[Download the latest Windows x64 ZIP](https://github.com/Gokulln10/Rollsend/releases/latest/download/Rollsend-Windows-x64.zip) and extract it. The ZIP includes the updater. Each tested build of the current `main` branch publishes a [GitHub Release](https://github.com/Gokulln10/Rollsend/releases) with a checksum. Other branches only produce build artifacts.

## First browser transfer

1. Start the app with Update-and-Run.bat or extract the downloaded ZIP and run Rollsend.exe. This is an unsigned development build. Windows may display a warning. Only allow network access on private networks.
2. Leave the console running. The pairing page opens in the default PC browser. If it doesn't, copy the local address printed in the console into that browser.
3. Click **Choose folder…** on the PC and confirm the folder in Windows. Rollsend immediately activates and remembers that folder. If you type or paste a path instead, click **Save**. Check the path under **Saving photos and videos to** before scanning. The initial folder is `%USERPROFILE%\Pictures\Rollsend`. If your saved drive is disconnected, select an available folder to restore the QR code.
4. Connect the phone to the same home network. The PC can use Ethernet. Scan the QR code with your phone camera. If several codes appear, pick the one matching your PC's Wi-Fi or Ethernet IPv4 address. You can check this with ipconfig.
5. Tap **Select photos & videos** and choose a small test batch. **Upload two files at once** is enabled for multiple files. Uncheck it for sequential uploads. Tap **Start transfer** and keep the browser in front, the phone unlocked and the PC awake. Check that a photo and a video open on the PC before sending a large batch.
6. Open the selected folder in File Explorer to see your files. The phone shows the confirmed path within that folder. For a batch, expand **File locations on PC**. The console lists full paths for saved files and duplicates. Close the console or press Ctrl+C to stop accepting uploads and invalidate the QR link.

## Import iPhone originals over Wi-Fi

An iPhone browser can convert a video or photo before Rollsend sees it. To keep the original files, export from Photos directly to a shared folder on the PC. Files connects to the PC and lets you choose that folder. You do not need to save a second copy of your camera roll on your phone.

### Set up once

1. On Windows, create a separate inbox such as `D:\iPhone Inbox`. Choose your usual **private** backup folder in Rollsend, for example `D:\Phone Backup`. Neither folder can be inside the other. Allow disk space for the inbox and the organized copies.
2. On your trusted private network, enable Windows file sharing. Right-click the inbox in File Explorer → **Show more options → Give access to → Specific people**. Share only the inbox with a password-protected Windows account that has **Read/Write** access. Keep password-protected sharing on. Rollsend does not change your shares, accounts or firewall settings. See [Microsoft's folder sharing instructions](https://support.microsoft.com/en-us/windows/experience/connectivity-networking/file-sharing-over-a-network-in-windows).
3. On Rollsend's PC page, expand **Import iPhone originals**. On the iPhone, open **Files → Browse → … → Connect to Server** and enter the displayed `smb://` address for your home network. Choose **Registered User**, enter your Windows username and account password, and open the inbox. Windows Hello PINs are for signing in on the PC. [Apple's file server guide](https://support.apple.com/en-ie/guide/iphone/iphe9aff429a/ios) explains how to reconnect.

### Send and import a batch

1. Start with one photo and one video. In **Photos**, select the items → **Share → Export Unmodified Original** (or **Export Unmodified Originals**). Go back to **Locations** if needed, choose the Windows server and save into the inbox. For later batches, create a fresh subfolder to avoid overwriting repeated camera filenames. This exports the version before edits. iCloud-only items may need to download. See [Apple's export instructions](https://support.apple.com/en-gb/111762).
2. Wait for the export to finish successfully. If it fails, re-export the affected items into a fresh folder before importing. The phone sends the files using Windows file sharing (SMB). Rollsend cannot show progress, resume, or validate the phone's original bytes during this step. A closed, incomplete export can look like a finished file.
3. On the PC under **Import iPhone originals**, click **Choose inbox…** and select the local inbox or the finished batch subfolder. Click **Import originals**. Rollsend scans subfolders, leaves the source files untouched, checks for duplicates and verifies the backup against each inbox file using SHA-256. It uses the same year/month rules as browser uploads, with the PC time zone for UTC-only movie dates. Any still and motion files exported for a Live Photo are copied as separate files.
4. Check the counts, any errors and the saved files before clearing the inbox or deleting phone originals. You can refresh the page or **Stop after this file**. Restart an import by selecting the same folder again. Verified duplicates are skipped and interrupted PC copies can resume. Unsupported files, links and dot-prefixed files are ignored. Dot-prefixed folders are skipped. Failed files stay in the inbox for retry.

The QR code is a separate transfer option. It is not required for an inbox import.

## Watch a video arrive on the PC

Leave the PC pairing page open and look under **Incoming transfers**. You can refresh the page during a transfer.

When you send multiple files, **Batch progress** appears above the active transfers. Each file has its own progress, transfer speed and estimated time left. When both files are arriving, the PC also shows their combined speed. The upper bar counts bytes across your whole selection, including verified duplicates and the parts of both files already on disk. The file count increases only after the PC verifies each file. If any files fail, the batch stays below 100% until you retry them successfully.

The batch estimate uses current upload speeds and the elapsed time for earlier files. Overlapping transfers count only once. The estimate adjusts as Rollsend identifies duplicates. Pausing keeps the totals and clears the estimate. Resuming or retrying files in the same selection keeps the original batch. Choosing a new selection starts a new batch, and Rollsend still checks for partial files on disk.

- **Checking for a copy** looks for a prior transfer. **Checking full checksum** means there is a possible match. The phone reads the file to confirm whether the PC already has the same content.
- **Receiving** counts bytes written to disk, including any bytes saved before an interruption. The phone can show more bytes sent while data is still in transit. Hover over the amounts on the PC to see exact byte counts.
- **Transfer speed** averages recent writes to disk. **Est. time left** covers the remaining upload for the current file. It excludes duplicate checks, verification and other files in the queue. The estimate updates as the connection changes and clears when the transfer stalls or finishes.
- **Waiting for data** appears after 12 seconds without a new write during upload. Check that the phone is unlocked, Rollsend is in the foreground and Wi-Fi is connected. Tap **Resume** on the phone if paused.
- **Verifying on PC** means all bytes have arrived. Wait for **Saved** and the path inside your selected folder. **Already on PC** shows the location of a verified existing copy.

The page shows the latest file and up to five recent ones. This view is private to the PC and clears when you change folders or restart Rollsend. Incomplete files remain available to resume in their original destination.

## Automatic year and month folders

New photos and videos go into subfolders of the location you choose. For example, a photo from March 2025 goes to `D:\Phone Backup\2025\03 - March\IMG_1234.HEIC`. Rollsend never moves files from older backups. It still recognizes their existing duplicate records.

- For photos, Rollsend reads the original capture date from embedded metadata such as EXIF, then tries embedded creation dates. Supported formats include JPEG, HEIC, HEIF, PNG, WebP, AVIF, TIFF and several RAW formats.
- For MOV, MP4, M4V, 3GP and 3G2, it prefers the recorded QuickTime date. For a UTC movie header, it uses the sending device’s current time zone, or UTC if unavailable. Edited files may contain the export date, and dates near midnight can differ if you have changed time zones since recording.
- When metadata is missing or unsupported, Rollsend checks for a valid date in common filenames such as `IMG_20250308_142000.jpg` or `2025-03-08_142000.mp4`. Other files go to `Unknown Date`. Upload time and file modification time are never used as capture dates.
- Identical content is skipped across all months in this backup. Different files with the same name in a month get numbered suffixes. Existing files keep their names.

## Large transfers and recovery

Rollsend can stream two different files at once. As soon as one finishes, the next file can start. Files may finish in a different order from your selection. Files with matching samples and sizes take turns so they never write to the same partial at the same time.

Parallel uploads can help when one transfer leaves bandwidth available. A single video still uses one stream. If your Wi-Fi is already busy or the phone gets warm, tap **Pause**, uncheck **Upload two files at once** and tap **Resume**. To compare speeds, use similar batches of new files or separate empty destination folders so duplicate detection doesn't skip the second run.

The phone starts with a quick duplicate check. It sends the size and a fingerprint of three 16 KiB samples from the start, middle and end of the file. Files up to 48 KiB fit entirely in the check. A possible match triggers a full SHA-256 comparison. Two files with matching samples can still be different, so Rollsend only skips a file after verifying the entire saved copy.

For a new file, the phone reads each buffer once and uses the same bytes for streaming and for a single SHA-256 checksum. A WebSocket carries the file and the final checksum over one connection. The PC independently hashes the complete file on disk before publishing it. The phone's progress bar tracks data sent and reserves 100% for the PC's confirmation. If the network blocks WebSockets, Rollsend can still use a conventional HTTP upload after calculating the checksum on the phone.

- **Pause** stops both transfers. **Resume** rechecks the saved part locally on the phone to rebuild the checksum and sends only the missing bytes. The PC keeps unfinished files in the selected folder's `.rollsend` subfolder and flushes writes to disk every 64 MiB and when each stream ends.
- If a connection drops after the data arrives but before the checksum, the PC keeps the complete partial file private. A fresh checksum can verify it without sending the file again.
- If Wi-Fi drops, the phone tries to reconnect up to three times. Each time, it checks how many bytes the PC has before sending more. If the PC saved the file but the reply was lost, the phone can confirm the saved copy without sending it again.
- The PC checks the complete file against the phone's checksum before saving it. If verification fails, the PC discards the bad copy and the phone automatically resends the entire file once. A second mismatch leaves the file under **Retry failed files**. Check that the original is available locally on the phone before retrying.
- After closing the tab or restarting Rollsend, scan the current QR code and reselect the same files. Keep the same destination to resume partial uploads, including those from earlier versions.
- Changing the destination stops an active upload. Tap **Resume** to send remaining files to the new location. Existing files and partial uploads stay in the old folder. Select it again to resume those partial files. Duplicate detection applies within each destination.
- Work in batches that your phone's media picker handles comfortably. This is a manual transfer tool. It cannot enumerate your entire library, run dependable background backups or confirm every library item was selected.
- Identical bytes previously saved through Rollsend are skipped, even if the sender changed the name. The PC checks the recorded copy again. If you move or rename files on the PC, they may be sent again. Different files sharing a name get numbered suffixes.
- Leave the .rollsend subfolder in place. It holds unfinished uploads, the duplicate index and sample hints. Rollsend checks older backups by size and full checksum until it has learned their samples. Abandoned partial uploads consume disk space. With Rollsend stopped, deleting a .part file discards that file's resume point.
- Check available disk space before starting. Use a local NTFS folder. Rollsend uses hard links to publish verified files without overwriting others. Avoid synced folders if you want files to stay local.
- Files match the bytes provided by the browser. A phone may convert formats, omit metadata or supply only part of a Live Photo. Cloud-only items may need downloading on the phone. Keep originals until you independently verify your backup.

## Connection and privacy

Browser transfers use unencrypted HTTP and WebSockets. Use only a trusted private LAN. Anyone with the current pairing link can upload and consume disk space. The receiver listens on private IPv4 interfaces including private VPN adapters. Do not forward the port. Uploaded files are not served by the web app. Inbox imports can only be started from the PC page. Access to the shared inbox is managed separately by Windows.

If pairing fails, check the private Windows Firewall rule, Wi-Fi client isolation, guest networks and VPNs. Restart after changing networks. To see startup errors, open PowerShell in the extracted folder and run .\Rollsend.exe.

For a different folder or port, start from PowerShell with

    .\Rollsend.exe -folder "D:\Phone Backup" -port 8081

## Development

Go 1.27.5, vendored QR encoder, image metadata reader and Gorilla WebSocket, and embedded js-sha256 0.11.1. No network dependencies at runtime.

    go test ./...
    go vet ./...
    GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/Rollsend.exe .

The browser integration test uses Node, locally installed Chrome and synthetic files on loopback. A local relay interrupts uploads, drops receipts and corrupts data to exercise recovery and the retry limit. From a Mac shell run

    mkdir -p .build
    go build -o .build/rollsend .
    npm install --prefix .build --ignore-scripts playwright-core jsqr pngjs ws
    NODE_PATH="$PWD/.build/node_modules" node tests/browser.cjs


To test large transfers locally, run `ROLLSEND_LARGE_TEST=1 go test ./...`. The browser test below uses a synthetic 500 MiB QuickTime file on disk. It checks the 48 KiB sample limit, one full read while streaming, the final checksum, PC confirmation, byte integrity and progress throughout the transfer.

    NODE_PATH="$PWD/.build/node_modules" TEST_MIB=500 node tests/video.cjs chrome
    node .build/node_modules/playwright-core/cli.js install webkit
    NODE_PATH="$PWD/.build/node_modules" TEST_MIB=500 node tests/video.cjs webkit

Add `TEST_PIPELINE=1` to either browser command to hold the first file mid-upload, check that the next video waits for its turn in sequential mode, and verify all three files arrive in order with identical bytes.

Use `TEST_RECOVERY=1` to interrupt a video with a damaged prefix, verify the exact resume offset and check that the browser resends the whole file after the checksum mismatch.

The parallel upload tests hold two requests open, pause both, resume from different offsets and verify progress as the files finish out of order. They also cover simultaneous duplicates and a checksum retry alongside a successful upload.

    NODE_PATH="$PWD/.build/node_modules" node tests/parallel.cjs chrome
    NODE_PATH="$PWD/.build/node_modules" node tests/parallel.cjs webkit

The desktop import tests use a temporary inbox and an independent backup. They check duplicate imports, folder separation, dates, source integrity, errors and refreshing the dashboard. Set `ROLLSEND_TEST_HEIC` to the imagemeta test fixture `testdata/images/iphone.heic` to exercise HEIC capture metadata.

    NODE_PATH="$PWD/.build/node_modules" TEST_MIB=577 node tests/import.cjs chrome
    NODE_PATH="$PWD/.build/node_modules" node tests/import.cjs webkit
