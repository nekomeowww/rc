# device-gpu-incompatible

The applied RuntimeDefinition `gvisor-no-gpu` disables the GPU Capability, and
the Device asks for one GPU. Resolution fails with reason
`IncompatibleRuntimeCapabilities` at `spec.gpu`. When Devices requested no
Features, this Device got a Pod with a GPU request that the runtime could not
serve.
