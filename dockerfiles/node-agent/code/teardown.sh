#!/bin/bash

echo "In teardown.sh"

# send message to cluster-head, inform node-agent to leave.
echo "${SLOT_ID}" > ${WORK_DIR}/task-body.txt
scalebox task add --headers '{"action":"slot-off"}'
# scalebox task add --headers '{"action":"slot-off"}' "${SLOT_ID}"
