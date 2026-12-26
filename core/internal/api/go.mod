module api

go 1.27.4

require (
	cluster v0.0.0
	device v0.0.0
	host v0.0.0
	llama v0.0.0
	proc v0.0.0
	worker v0.0.0
)

replace (
	cluster => ../cluster
	device => ../device
	host => ../host
	llama => ../llama
	proc => ../proc
	worker => ../worker
)
