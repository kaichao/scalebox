#!/bin/bash

echo "In run.sh"

if [ $# -eq 1 ]; then
    node-agent "$1"
elif [ $# -eq 2 ]; then
    node-agent "$1" "$2"
else
    echo "Usage: $0 <arg1> [arg2]" >&2
    exit 1
fi
