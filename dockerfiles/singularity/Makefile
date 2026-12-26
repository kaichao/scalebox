SINGULARITY_VERSION ?= 3.8.7
IMAGE_NAME ?= singularity:$(SINGULARITY_VERSION)

.PHONY: build check run bash clean

build:
	docker build --no-cache \
		--build-arg SINGULARITY_VERSION=$(SINGULARITY_VERSION) \
		-t $(IMAGE_NAME) .

check:
	docker run --rm $(IMAGE_NAME) --version

run:
	docker run --rm --privileged -v "$(CURDIR):/work" $(IMAGE_NAME) $(ARGS)

bash:
	docker run --rm -it --entrypoint bash -v "$(CURDIR):/work" $(IMAGE_NAME)

clean:
	docker rmi $(IMAGE_NAME)
