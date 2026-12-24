IMAGE_NAME:=scalebox.net/platform/node-agent:latest

build:
	DOCKER_BUILDKIT=1 \
	docker build --network=host \
		-f Dockerfile -t $(IMAGE_NAME) ../..

dist-bio: build
	docker-dist n0 $(IMAGE_NAME)

dist: build
	docker-dist p419 $(IMAGE_NAME)

singularity:
	mkdir -p ~/singularity/scalebox/
	date
	singularity build -F ~/singularity/scalebox/node-agent.sif docker-daemon://$(IMAGE_NAME)
	date

dist-sing-bio: singularity
	ssh myuser@n0 "mkdir -p ~/singularity/scalebox/"
	scp ~/singularity/scalebox/node-agent.sif myuser@n0:singularity/scalebox/

dist-sing-dcu: singularity
	ssh n0 "mkdir -p ~/singularity/scalebox/"
	scp ~/singularity/scalebox/node-agent.sif n0:singularity/scalebox/

dist-sing: singularity
	ssh login1 "mkdir -p ~/singularity/scalebox/"
	scp ~/singularity/scalebox/node-agent.sif login1:singularity/scalebox/

push:
	docker push $(IMAGE_NAME)

clean:
	docker rmi $(IMAGE_NAME)
