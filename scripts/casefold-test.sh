#!/bin/sh
# Run the case fold test of the temp folder check and the state folder check on a real case-folding file system.
# The script makes an ext4 image with casefold, mounts it, marks a folder with chattr +F, and runs the test with that folder in BEEHEST_TEST_CASEFOLD_DIR.
# It needs sudo, mkfs.ext4 and chattr, and a kernel with ext4 casefold. It fails when the test does not print a PASS line, so a skip never reads as a pass.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
test_name='TestCheckOutsideSource_OnARealCaseFoldingFileSystemRefusesTheSameFolderInOtherCase'

work=$(mktemp -d)
mnt="$work/mnt"
log="$work/test.log"

# The mount stays until the script ends, whatever ends it.
trap 'if mountpoint -q "$mnt"; then sudo umount "$mnt"; fi' EXIT TERM INT HUP

truncate -s 64M "$work/casefold.img"
sudo mkfs.ext4 -q -F -O casefold "$work/casefold.img"
mkdir "$mnt"
sudo mount -o loop "$work/casefold.img" "$mnt"
sudo mkdir "$mnt/fold"
sudo chattr +F "$mnt/fold"
sudo chown "$(id -u):$(id -g)" "$mnt/fold"

# A plain stat of the folder in other case: a folder that does not fold case would make the test fail on its precondition, not on the fold.
touch "$mnt/fold/a"
stat "$mnt/fold/A" > /dev/null || { echo "casefold-test: $mnt/fold does not fold case"; exit 1; }

cd "$root"
BEEHEST_TEST_CASEFOLD_DIR="$mnt/fold" go test -count=1 -v -run "^$test_name\$" ./internal/cli/ 2>&1 | tee "$log"

# A skip prints no PASS line for the test.
grep -q "^--- PASS: $test_name " "$log" || { echo "casefold-test: $test_name did not pass"; exit 1; }
echo "casefold-test: ok"
