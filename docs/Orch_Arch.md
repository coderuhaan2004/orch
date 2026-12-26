## Requirements
1. VSCode Plugin (worker/client) so that it can read the codebase.
   1. VSCode Plugin for PCs.
   2. Android Mobile Phones (termux apt package).
1. Easy to connect the devices (mobile/PC).
   1. Custom configurations that can be easily put.
   2. Discover devices running the app on same network.
      1. For mobile phones, we can add functionality for USB connection as well.
1. Agent Harness to delegate work.
1. **Important**: Minimal build setup (in time as well as resources).

## Characters
1. Host (Client): Gives prompt and/or pools GPU.
1. Worker: Pools GPU.
## Connection
1. Worker runs our apt package binary.
1. Worker builds llama.cpp source with same build flags.
1. Runs the rpc-server binary with config. 
1. Broadcasts its connection details and its compute capabilities and small benchmark score (system agnostic) through UDP to the host (through Go net library).
1. Host gets the lists of running servers. The host read `remoteAddr.IP` from `conn.ReadFromUDP()`
   1. Can select which workers it needs. The host will be able to check capabilities and benchmark score and choose device accordingly.
1. After selecting, the host gives the custom`--tensor-split` config based on the devices' capabilities.
## Design Decisions
1. Using Go libraries for system agnositic compatibility.
1. A general well-designed interface of Go with typescript for easy integration with VSCode Plugin. Go source should not assume the VSCode Plugin based requirements.
   1. Interface for compatibility with different vendors' harnesses.
