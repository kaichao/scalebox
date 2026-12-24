#!/bin/bash

echo "In setup.sh,WORK_DIR=${WORK_DIR},SLOT_ID=$SLOT_ID"

mkdir -p ${WORK_DIR}/.scalebox

echo "NUM_SLEEP_COUNT=$MAX_SLEEP_COUNT" > ${WORK_DIR}/.scalebox/agent.env

if [[ "$ENABLE_TEMP_CLEAN" == "yes" ]]; then
    /app/share/bin/delete_tmp.sh
fi

mb0=$(get-partition-mb.sh /tmp)
mb1=$(get-partition-mb.sh /dev/shm)
mb2=$(du -ms /local_data_root/var/crash 2> /dev/null |cut -f 1)
mb3=$(du -ms /local_data_root/var/log 2> /dev/null |cut -f 1)
extra_headers="/tmp:$mb0,/dev/shm:$mb1,/var/crash:$mb2,/var/log:$mb3"

# /opt/gridview/slurm/bin/scontrol
slurm_end_time=$(ssh localhost scontrol show jobid="${SLURM_JOB_ID}" | grep EndTime | grep -oP 'EndTime=\K\S+')
echo "slurm_end_time:${slurm_end_time}"

num_of_dcu=$(rocm-smi | grep -c "^[0-9]")
# send message to cluster-head, to inform node-agent startup.
# scalebox task add --headers '{"action":"slot-on"}'
scalebox task add --header action=slot-on \
    --header hostname="${HOSTNAME}" \
    --header slurm_job_id="${SLURM_JOB_ID}" \
    --header slurm_end_time="${slurm_end_time}" \
    --header max_sleep_count="${MAX_SLEEP_COUNT}" \
    --header num_of_dcu="${num_of_dcu}" \
    --header extra_headers="${extra_headers}" \
    "${SLOT_ID}"
code=$?

echo "In setup.sh, exit_code=$code"

exit $code