APP_FILE=app.yaml
ENV_FILE=scalebox.env

APP_ID ?=

run:
	scalebox run --env-file=$(ENV_FILE) --app-file=$(APP_FILE)

inline-test:
	CLUSTER=inline-cluster IMAGE_NODE_AGENT=/root/singularity/scalebox/node-agent.sif HOSTS=n-00 START_MESSAGE=any \
		scalebox run --env-file=$(ENV_FILE) --app-file=$(APP_FILE)

update-sleep-count:
	@test -n "$(APP_ID)" || { echo "APP_ID is required, e.g. make update-sleep-count APP_ID=1"; exit 1; }
	@echo "`date +%s`,+100" | scalebox task add --app-id $(APP_ID) --sink-module node-agent --headers '{"action":"update-sleep-count"}'

shell-exec:
	@test -n "$(APP_ID)" || { echo "APP_ID is required, e.g. make shell-exec APP_ID=1"; exit 1; }
	@echo "`date +%s`,$$(echo -n "ls -l /" | base64)" | scalebox task add --app-id $(APP_ID) --sink-module node-agent --headers '{"action":"shell-exec"}'
