# device-gpu-feature

A Device that asks for a GPU requests the `gpu` Feature, and nothing else
(ADR 0016: Devices request fewer Features than Workspaces). The gVisor preset
provides GPUs through `nvproxy`, so `runtime.features` lists `gpu` in mode
`NVProxy` and the Feature is part of the plan fingerprint. When Devices
requested no Features, the list was empty.
