#!/bin/bash

top_level_dir="/tmp/scalebox"

# 查找并遍历所有名为 work-* 的子目录
find "$top_level_dir" -type d -name 'work-*' | while read -r dir; do
    # 检查目录中是否包含 agent.env 文件
    if [ -f "$dir/.scalebox/agent.env" ]; then
        echo "Skipping $dir because it contains agent.env"
    else
        echo "Deleting $dir"
        rm -rf "$dir"
    fi
done

rm -f /tmp/scalebox-std*
rm -rf /tmp/scalebox/mydata/* /dev/shm/scalebox/mydata/*
rm -rf /tmp/presto*
