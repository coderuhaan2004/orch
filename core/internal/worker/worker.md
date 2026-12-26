## Implementation
1. Dont run the `rpc-server --host ...` till the host doesnt allow to run.
2. When the worker runs our binary initially, only beacon get initialized to send the beacon info to the host and will wait for the host's permission to start `rpc-server`.
3. The message constants like `allow`, `reject`, `info`, can be kept according to the standards in `beacon.go`. I think it will enum type MessageType.
4. The memory pool limit is passed as flag in `rpc-server`

## Future optimizations
1. **Unicast beacons after `allow`.** Once the worker knows the host's IP (the `from` address in `waitForHost`), send beacons straight to it instead of broadcasting. On Wi-Fi, broadcast frames go out at the lowest basic rate and wake every device on the network; unicast uses the normal data rate.
2. **TCP proxy in front of `rpc-server`** (archi.md §4.4). `rpc-server` would listen on `127.0.0.1:50053` and a small Go proxy on `0.0.0.0:50052` would forward to it. The proxy checks run once per connection, so inference only pays one loopback hop (~0.1 ms per token). It would give:
   - `allow_hosts` filtering, so only the allowed host IP can connect,
   - a clean refusal for a second host instead of a hanging connection,
   - busy status taken from the open connection, and
   - a place to add a TLS or pre-shared-key handshake later.