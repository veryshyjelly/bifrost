# Wait for OpenWA during active bootstrap

After a cold boot the gateway can take longer than the bridge to start. Keep
one unready, lease-owning runtime instead of restarting it on transient reads
or disconnected sessions. The bridge must never start or re-pair a session.
