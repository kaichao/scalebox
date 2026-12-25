#!/bin/bash

# Print the available space (MB) of the partition containing the given path.

if [ -z "$1" ]; then
    echo "Please provide a directory path as an argument" >&2
    exit 1
fi

dir="$1"
while [ ! -d "$dir" ] && [ "$dir" != "/" ]; do
    dir=$(dirname "$dir")
done

mount_point=$(df -P "$dir" | awk 'NR==2 {print $6}')
if [ -z "$mount_point" ]; then
    echo "Unable to obtain mount information for directory $1" >&2
    exit 2
fi

free_space=$(df -m -P "$mount_point" | awk 'NR==2 {print $4}')
if [ -z "$free_space" ]; then
    echo "Unable to obtain partition information for directory $1" >&2
    exit 3
fi

echo "${free_space}"
