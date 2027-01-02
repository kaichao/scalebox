IMAGE_NAME:=scalebox.net/platform/qsync:latest
QSYNC_IMAGE ?= kaichao/qsync:latest
APT_MIRROR ?= mirrors.tuna.tsinghua.edu.cn

build:
	DOCKER_BUILDKIT=1 docker build --network=host \
		--build-arg QSYNC_IMAGE=$(QSYNC_IMAGE) \
		--build-arg APT_MIRROR=$(APT_MIRROR) \
		-t $(IMAGE_NAME) .

build-singularity:
	@mkdir -p ~/singularity/scalebox/
	@date
	@docker save $(IMAGE_NAME) -o /tmp/qsync.tar
	@singularity build -F ~/singularity/scalebox/qsync.sif docker-archive:///tmp/qsync.tar
	@rm -f /tmp/qsync.tar
	@date

push:
	docker push $(IMAGE_NAME)

pull:
	docker pull $(IMAGE_NAME)

clean:
	docker rmi $(IMAGE_NAME)

run: build
	docker run -it --rm --entrypoint bash $(IMAGE_NAME)
