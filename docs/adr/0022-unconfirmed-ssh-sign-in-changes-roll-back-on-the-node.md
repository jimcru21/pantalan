---
status: accepted
---

# Unconfirmed SSH sign-in changes roll back on the Node

A Dashboard change to a Node's SSH sign-in settings is temporary until the Admin confirms a fresh SSH login. The Node keeps the previous settings and rolls back an unconfirmed change when its timer expires or it reboots, without waiting for the Dashboard or the Node agent. This needs persistent recovery state on each Node, but avoids relying on the connection the Admin may need SSH to repair.
