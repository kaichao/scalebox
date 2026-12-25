IMAGE_NAME:=scalebox.net/platform/forge-router:latest
APT_MIRROR ?= mirrors.tuna.tsinghua.edu.cn

build:
	DOCKER_BUILDKIT=1 docker build --network=host \
		--build-arg APT_MIRROR=$(APT_MIRROR) \
		-f Dockerfile -t $(IMAGE_NAME) ../../..

dist: build
	docker save $(IMAGE_NAME) | zstdmt | pv | ssh p419 'zstd -d | docker load'

push:
	docker push $(IMAGE_NAME)

run:
	docker run -it --network host --entrypoint bash --rm $(IMAGE_NAME)

clean:
	docker rmi $(IMAGE_NAME)
