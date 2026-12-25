#!/bin/bash

echo "In setup.sh,WORK_DIR=${WORK_DIR},SLOT_ID=$SLOT_ID"

mkdir -p ${WORK_DIR}/.scalebox

echo "NUM_SLEEP_COUNT=$MAX_SLEEP_COUNT" > ${WORK_DIR}/.scalebox/agent.env

if [[ "$ENABLE_TEMP_CLEAN" == "yes" ]]; then
    /app/share/bin/delete_tmp.sh
fi

# 容器内 $HOSTNAME 在 Slurm srun 下会沿用批处理节点名，改从本机取真实主机名
host=$(ssh -o BatchMode=yes -o ConnectTimeout=3 localhost hostname 2>/dev/null)
if [[ -z "$host" ]]; then
    host=$(hostname)
fi

mb0=$(/app/share/bin/get-partition-mb.sh /tmp)
mb1=$(/app/share/bin/get-partition-mb.sh /dev/shm)
mb2=$(du -ms /local_data_root/var/crash 2> /dev/null |cut -f 1)
mb3=$(du -ms /local_data_root/var/log 2> /dev/null |cut -f 1)
extra_headers="/tmp:$mb0,/dev/shm:$mb1,/var/crash:$mb2,/var/log:$mb3"

# /opt/gridview/slurm/bin/scontrol
JOB_INFO=$(ssh -o BatchMode=yes -o ConnectTimeout=5 localhost scontrol show job "${SLURM_JOB_ID}" 2>/dev/null)
lines=$(echo "$JOB_INFO" | grep -c "Partition=")
if [ "$lines" -gt 1 ]; then
    JOB_INFO=$(echo "$JOB_INFO" | awk -v jobid="JobId=$SLURM_JOB_ID" '
    BEGIN { print_block = 0 }
    /^JobId=/ {
        print_block = ($1 == jobid)
    }
    /^JobId=/ && $1 != jobid && print_block {
        exit
    }
    print_block { print }
    ')
fi
slurm_end_time=$(echo "$JOB_INFO" | grep -oP 'EndTime=\K\S+' | head -1)
echo "slurm_end_time:${slurm_end_time}"

num_of_dcu=$(echo "$JOB_INFO" | grep -oP 'TresPerNode=.*gres:dcu:\K[0-9]+' | head -1)
if [[ -z "$num_of_dcu" ]]; then
    num_of_dcu=$(ssh -o BatchMode=yes -o ConnectTimeout=5 localhost rocm-smi 2>/dev/null | grep -c "^[0-9]")
fi
# send message to cluster-head, to inform node-agent startup.
# Use --headers JSON: --header is a StringSlice and would split extra_headers on commas.
headers=$(cat << EOF
{
    "action": "slot-on",
    "hostname": "${host}",
    "slurm_job_id": "${SLURM_JOB_ID}",
    "slurm_end_time": "${slurm_end_time}",
    "max_sleep_count": "${MAX_SLEEP_COUNT}",
    "num_of_dcu": "${num_of_dcu}",
    "extra_headers": "${extra_headers}"
}
EOF
)
scalebox task add --headers="${headers}" "${SLOT_ID}"
code=$?

echo "In setup.sh, exit_code=$code"

exit $code
