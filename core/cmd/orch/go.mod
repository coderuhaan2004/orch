module orch

go 1.27.4

require (
	api v0.0.0
	cluster v0.0.0
	device v0.0.0
	host v0.0.0
	llama v0.0.0
	proc v0.0.0
	worker v0.0.0
)

replace (
	api => ../../internal/api
	cluster => ../../internal/cluster
	device => ../../internal/device
	host => ../../internal/host
	llama => ../../internal/llama
	proc => ../../internal/proc
	worker => ../../internal/worker
)
