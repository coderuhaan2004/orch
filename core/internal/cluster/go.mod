module cluster

go 1.27.4

require (
	device v0.0.0
	proc v0.0.0
)

replace (
	device => ../device
	proc => ../proc
)
