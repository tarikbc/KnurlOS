# Opening an existing data volume

I use this procedure for an existing LUKS2 and Btrfs set.
I use [Disk setup](STORAGE.md) for a new layout or a read-only preview of other files.

I prefer a separate Debian system disk. The panel, my private network and the alert settings must work while my data disks are locked. The panel password signs me in. The disk passphrase opens my data. A passkey cannot unlock a disk.

## Before registration

- I keep a verified backup and a separate copy of my recovery key.
- I use existing LUKS2 data devices with one Btrfs file system across the open devices. Each device needs a stable, unique serial number. The passphrase must work on every member. Each key slot must fit the 512 MiB memory limit.
- I install `cryptsetup-bin` and `btrfs-progs` on Debian 13. The panel package suggests these packages. A server that only shows status does not need them.
- I reserve `/srv/knurl` for this one mount. The directory must be empty. I leave volumes with existing mount or automatic unlock rules under their current management. I never register the system disk.
- I test the private network and the trusted panel address from my phone before I depend on remote access. This feature does not open a port on my router.

## Which disks can open

A root administrator creates `/etc/knurlos/disks.json`. I use a root-owned directory and a regular root-owned file with mode 0600. The file contains no secrets. The browser cannot provide a device path or a command.

I read the **LUKS UUID** on the closed device. I read the **Btrfs UUID** on its open mapping. I use the full serial from the physical disk, even for a partition. I check the values with `lsblk -o NAME,TYPE,SERIAL,FSTYPE,UUID,MOUNTPOINTS`.

The panel usually shows the last characters of the serial number. I compare the full numbers when the endings match.

Here is an example with two existing disks. The identifiers are examples.

```json
{
  "filesystem": "864aac6c-9aed-41d7-9bc7-b28252ad8088",
  "members": [
    {"number": 1, "serial": "EXAMPLE-1T4P", "uuid": "c935a74d-17af-4ecd-8d1f-621346388b54"},
    {"number": 2, "serial": "EXAMPLE-9PX4", "uuid": "8e021419-688d-44c1-95e6-2be2984d3d5d"}
  ],
  "units": ["photos.service"],
  "recovery": "text"
}
```

For a registered partition, I keep the partition UUID in `partUUID`.
The `start` and `sectors` fields record the start and length in 512-byte sectors.
I preserve the exact values from the registration.
I never substitute the parent disk for a partition.

The numbers also select the mapper names `knurl-1` and `knurl-2`. I do not reuse an existing mapper name. I omit `recovery` if the disks have no separate key. The setting `text` preserves an existing LUKS recovery key exactly. The setting `groups` is only for a key already provisioned as 48 digits with a Luhn check digit in each group of six. I never convert an existing key to that format.

The `units` list tells the panel which services to check after mounting. It does not change any Debian service. I attach my data services to `knurlos-data.target` myself. I remove any other automatic start path for those services before I rely on that order. For example, the install section of my own service can contain `WantedBy=knurlos-data.target`. The service also needs a mount requirement for `/srv/knurl`. I do not put the gate, SSH, the private network or the panel in that target.

## What happens after a restart

1. I sign in at the trusted address. I check the disk labels and the list of services that must wait.
2. I enter the disk passphrase. KnurlOS opens each member separately. It checks the mounted file system before it starts the data target.
3. If the browser loses the connection, I check progress. A second request for the same attempt does not restart the operation.
4. If the operation stops after opening all disks, I can resume the mount or service start. The panel checks the disk set again without submitting another key.
5. If a disk is missing, I check cables and labels first. After a previously verified redundant layout, the panel can offer a separate read-only recovery action. It does not start data services with a missing member. An unknown layout stays closed.
6. If the passphrase fails, I can try an existing recovery key. No panel password reset can replace a lost disk key.

The root service keeps the last 256 operation results in `/var/lib/knurlos-open/activity.json`. It records the time, owner ID, operation ID, member number and result. It never includes the passphrase.

Opening the disks creates no file system or new key slot.
I use [the storage guide](STORAGE.md#the-connection-or-power-failed) for a disk operation that stopped before its final checks.
The storage worker keeps its operation records in `/var/lib/knurlos-storage/jobs.json`.

## Manual read-only access

I keep this procedure, my registration and a verified backup away from the server.
I use a separate Debian recovery system with `cryptsetup-bin` and `btrfs-progs`.
I use this example only for a complete two-member set with both disks closed.
I stop if a member is absent, a mapping already exists or another system controls the disks.
I never force assembly or repair during this check.

I compare the labels and LUKS UUIDs with my registration.
For each registered partition, I check the start sector and the size in bytes.
I multiply the registered sector count by 512 to get the size in bytes.

```sh
lsblk --bytes -o NAME,TYPE,START,SIZE,SERIAL,FSTYPE,UUID,PARTUUID,MOUNTPOINTS
```

I replace `FIRST-LUKS-UUID` and `SECOND-LUKS-UUID` with the two verified LUKS UUIDs.
I use two unused mapping names.
I enter the disk passphrase only at each prompt.
I stop if either command fails.

```sh
sudo cryptsetup open --readonly --type luks2 /dev/disk/by-uuid/FIRST-LUKS-UUID read-1
sudo cryptsetup open --readonly --type luks2 /dev/disk/by-uuid/SECOND-LUKS-UUID read-2
sudo udevadm settle
lsblk -o NAME,RO,FSTYPE,UUID,MOUNTPOINTS
```

I check that both mappings show `RO` as `1` and the expected Btrfs UUID.
I stop if either mapping has a mount point.
I create a new, empty directory.
I stop if the directory already exists.

```sh
sudo mkdir /mnt/knurl-read
```

I mount the complete file system for reading with log replay off.

```sh
sudo mount -t btrfs -o ro,nologreplay,nodev,nosuid,noexec /dev/mapper/read-1 /mnt/knurl-read
findmnt --mountpoint /mnt/knurl-read -o TARGET,FSTYPE,OPTIONS
```

I check for `ro` before I copy files to a separate device.
The last changes before a power cut might need log replay.
I keep the originals even if some recent files do not appear.

After I verify the copy, I leave the directory and close any files.
I unmount the file system first.

```sh
sudo umount /mnt/knurl-read
```

I close my two mappings only if the unmount succeeds.

```sh
sudo cryptsetup close read-2
sudo cryptsetup close read-1
```

I keep my recovery material after [package removal](STORAGE.md#removal-and-fallback).

## Alerts

I open **Server → Alerts** when I want an alert. The panel also offers this after a successful unlock. I can decline it.

- **This device.** I use the trusted address. On iPhone, I open the Home Screen app first. I allow notifications and confirm that I received the test. I can turn off this destination from the same page. When the disks lock, I get one warning. A successful unlock clears it in the panel without another notification.
- **Email.** I use a public mail server name for implicit TLS on port 465. The account is the full sender email address. The server must support AUTH PLAIN over TLS. I use an app password and check my inbox before I confirm receipt.
- **Outside signal.** A server without power cannot send an alert. I create a separate HTTPS check at a Healthchecks-compatible service. I set a one-minute period and four minutes of grace. I configure a warning route there. I enter its private check URL in the panel. The gate sends an empty request every minute. It sends no file names or server labels. The service can see the source IP. A successful test means the service accepted the signal. I also test the warning route at the service. I pause the outside check before I stop the signal.

The gate keeps the delivery settings on the system disk in a private file. It accepts public DNS names and verifies TLS. It refuses local destinations and redirects. It supports one email destination and up to 32 destinations in total. Only confirmed phone and email destinations receive incident alerts. The gate keeps pending delivery status separately for each destination. After a failure or restart, the panel checks the facts before another attempt.

Disk, mount, SMART and job events trigger checks. A capacity change without a related event can wait until the next event or open page. The panel does not poll sleeping disks for notifications.
