# Part 3. Disks and setup

I use this development version on disposable Debian 13 machines with test files.
I never use a disk that holds my only copy of a file.

I open **Server → Disks → Disk setup** as the owner.
I can also select **Disk setup** after I create the owner account.
Family accounts cannot review disks or approve changes.

## Before I start

1. I open a file from a backup on a different device.
2. I compare the serial numbers on the labels with the numbers in the panel.
3. I check the size and the partition number of each target.
4. I stop if two labels look alike and I cannot confirm the full serial numbers.

A slot number or a Linux device name can refer to a different disk after a restart.
I leave Debian, boot, swap and mounted volumes under their current control.
KnurlOS can offer an existing data partition on the system disk after it checks the boundaries.
It does not resize partitions.
If that disk fails, I can lose Debian and the data together.

I use `cryptsetup-bin` and `btrfs-progs` for encrypted storage.
An XFS preview needs `xfsprogs`.
A Linux software mirror needs `mdadm`.

## I want to keep my files

I select **Review** for the disk with my files.
For an encrypted disk, I enter its current disk passphrase.
The preview reads the disk without journal replay or repairs.

The preview supports clean ext4, XFS and Btrfs volumes.
It can also read a complete, clean Linux RAID1 mirror or a supported LUKS2 volume.
A missing member, conflicting signatures or a dirty journal can stop the preview.
I use the original system to check the disk and my backup.
I never treat an unknown disk as empty.

The panel lists up to 128 top-level folders.
It does not follow symbolic links.
A partial list cannot prove that a disk contains no other files.

1. I leave the folder boxes clear if I want no group access.
2. If necessary, I select individual folders for the `knurlos-files` group.
3. I select **Review changes**.
4. I check the folder names and the proposed access.
5. I select **Check the owner**.
6. I confirm **Keep the files** only if the changes match my choice.

KnurlOS adds `knurlos/` at the top of the volume.
An existing item with that name stops this step.
The group can read and enter the selected folders.
KnurlOS leaves existing owners in place and does not change access recursively.
It stops if the new access would change existing effective rights.

This step creates no network share and adds no encryption.
It leaves the original file system in place.
Ext4 and XFS do not provide Btrfs snapshots or repair from another Btrfs copy.

## I want new encrypted storage

**A new layout erases the selected disks or partitions.**
A disk with no known file system can still contain data.
I review each disk first.
I select **New layout**, choose the targets and select **Compare layouts**.

| Layout | Minimum physical disks | Approximate space on three 4 TB disks | Disk failures the complete layout can tolerate |
|---|---:|---:|---:|
| One copy | 1 | 12 TB | 0 |
| Two copies | 2 | 6 TB | 1 |
| Three copies | 3 | 4 TB | 2 |

KnurlOS selects two copies by default when I choose two or more physical disks.
I can stop a sample disk to see which of the six example files still have a copy.
The example does not predict actual file locations.

The table excludes encryption and file system overhead.
Different disk sizes can reduce the estimate.
I check the actual free space after setup.
Extra copies on one server cannot protect me from accidental deletion or loss of the server.

1. I select **Use this layout**.
2. I enter a new disk passphrase twice. The minimum length is 12 bytes.
3. I write all eight groups of six digits on paper, including leading zeros.
4. I select **Check my paper**.
5. I enter the requested group from the paper.
6. I review each erase target and the number of copies.
7. I select **Check the owner**.
8. I check the labels again before I confirm.

KnurlOS checks the owner for each plan.
After 15 minutes, it asks for the panel password or a passkey.
A disk passphrase alone cannot approve an erase.
A change to the disk list or an expired plan requires a new review.

I can select **Cancel** before the final confirmation.
To confirm an erase, I slide the control to the end.
With a keyboard, I press End and then Enter on the slider.
With **Confirm without dragging**, I select the consent box and then the final button.

KnurlOS uses LUKS2 on each member and one Btrfs file system at `/srv/knurl`.
For a new layout, KnurlOS sets `syncWrites` in the registration.
This selects the [Btrfs `notreelog` mount option](https://btrfs.readthedocs.io/en/latest/btrfs-man5.html).
The file system commits synchronized writes to the main tree.
Read-only recovery can then show these writes without replaying the tree log on the surviving disk.
Applications that call `fsync` frequently can take longer.
An older registration keeps its existing behavior. I check a separate backup before depending on read-only recovery.
It checks the keys and the data, metadata and system profiles.
I wait for **Operation complete** before I rely on the new layout.

## I need to add, replace or move a disk

I check the backup before each change.
I shut down the server before I touch a disk or cable.
I wait for the power light to go out.

- **Add a disk**. I check the new label and the proposed number of copies.
- **Replace a disk**. I use a replacement at least as large in bytes as the original.
  - If the original disk still works, I keep it connected until KnurlOS copies the files and verifies the replacement.
  - I use a separate connection for the new disk. I stop if I cannot connect both disks together.
  - If the original disk is missing, I leave all remaining disks connected. I check the cables before I continue.
- **Change the layout**. I check how many failures the new layout can tolerate. Fewer copies reduce protection.
- **Repair on the remaining disks**. I use this only when KnurlOS verifies the previous layout and offers the action. I keep the old disk separate.
- **Move to encrypted storage**. I use an unmounted ext4, XFS or Btrfs source and a separate spare disk. I allow extra space for metadata. KnurlOS compares the copy in `/srv/knurl/files/import` with the original. I keep the original until I verify the new copy and my separate backup.

I select **Check the new disk** after a hardware change.
If the new disk needs inspection, I select **Inspect** beside its label.
I compare the label again after the check.
I never disconnect the source to make room for the new disk.
One copy gives me no protection if I lose the source.
I stop if the label or size differs.
Adding or replacing a member erases the new target.
I keep the current disk passphrase and recovery key available.
I wait for the final checks before I change another disk.

## The connection or power failed

| What I see | What I do |
|---|---|
| The browser lost the connection | I return to **Disk setup** and check the existing operation. I do not submit the change again. |
| The disks are locked | I follow [the startup checks](OPEN.md#what-happens-after-a-restart). |
| A disk is missing | I check its label and cables with the power off. I use read-only recovery first if the panel offers it. |
| The operation stopped | I check the last recorded step and the member number. I leave the disks connected. |
| A key change stopped | I keep both keys and both papers. A missing disk can still accept the old key. |

I copy important files to another device before I attempt a repair.
A recorded step can show where work started.
It cannot prove that the step finished.
If the result remains uncertain, I stop and keep the operation records.
I do not repeat an erase or clear a record to start another job.
A package rollback cannot undo a disk write.

### The first format stopped

**Check again** reads the operation status.
If the first format stopped before it wrote any data, I can select **Check for an empty disk**.
I enter my panel password and select **Check without writing**.
KnurlOS checks each original target. This check never starts a format.

If KnurlOS verifies all the original blank targets, it marks the old setup as stopped.
I select **Start a new review** to check my choices again.
I still need to approve any new operation separately.

If KnurlOS cannot verify every target, I keep the disks connected and check the labels.
I do not format the disks.

### An interrupted key change

1. I reconnect all original members with the power off.
2. I restart the server and open the disks.
3. I select **Check again** for the interrupted operation.
4. I select **Finish the key change** only if KnurlOS verifies the full set.
5. I enter the original disk passphrase.
6. I enter the same replacement passphrase or all 48 digits from the new recovery paper.
7. I enter the panel password.
8. I check each disk label before I confirm.

Finishing the change can remove the old key from the disks.
I keep both keys until the operation finishes and I verify all members.
I stop if I cannot identify the original disks or the replacement key.

## Keys and disk care

I keep the paper away from the server.
If I lose both keys while the disks are locked, a panel password reset cannot recover my files.
The encrypted volume holds a root-only key file in `system/private/recovery`.
I exclude that directory from shares, snapshots and backup selections.

I use **Show the recovery key** only in private.
KnurlOS checks my panel password and disk passphrase first.
For a key change, I wait for every member to accept the new key and reject the old key.
I keep old keys that separate backups still need.

The nightly timer checks which tasks are due.
KnurlOS defers work on locked or sleeping disks.
It requests a short disk self-test each week.
A test start alone gives no result.
Every 30 days, it checks Btrfs data with checksums and tests the stored recovery key on supported disks.
A file without data checksums needs its own backup check.

I use **Test the paper** to check one group.
The panel shows the automatic check and my paper check separately.
I keep the backup until I check any repairs.
If no copy passes, I recover the file from a separate backup under a different name.

I check progress, repairs and paper reminders in the panel.
KnurlOS sends no email or phone alert for routine progress, paper reminders or successful unlocks.
I can enable [alerts](OPEN.md#alerts) for problems that need action.
An empty inbox cannot prove that a disk passed a check.

## I need a new system disk

The encrypted set can hold a limited registration copy in `system/settings.json`.
KnurlOS refreshes it during nightly care when the set is available.
This file cannot restore my data or replace a backup.

1. I complete the local owner setup on the new Debian system.
2. I review the encrypted disks together with the original disk passphrase.
3. I select **Restore settings** if the panel recognizes the set.
4. I check the previous owner, the date, the disk labels and the current owner.
5. I approve only a registration that I recognize.
6. I open the registered disks and check the files.

The current sign-in stays in place.
The registration copy contains no sessions, passkeys, disk secrets, network credentials or alert destinations.
It does not start services from the old installation.

## Removal and fallback

I save [the manual opening procedure](OPEN.md#manual-read-only-access) off the server first.
I keep the registration, current header backups and operation records with my recovery material.
I wait for all disk operations to finish before I use `apt remove knurlos`.
If the package blocks removal, I check the operation. I never force removal.

The package leaves the data disks and `/etc/knurlos/disks.json` in place.
Even a purge keeps the header backups in `/var/lib/knurlos-storage/headers/`.
A purge removes local accounts and gate settings.
I return to an older package only if it understands the current registration and operation records.

An old header backup can still permit access with an old passphrase.
Removing a key slot or the package does not prove that a disk is safe to sell.
I keep the disk until I can verify removal of the data and account for all header copies.
