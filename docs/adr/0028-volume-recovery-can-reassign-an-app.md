# Volume recovery can reassign an App after Node loss

[ADR 0023](0023-apps-and-databases-choose-their-app-node.md) prohibits moving an App with Volumes because changing its assignment does not move its files. Once the Admin confirms the original App Node is isolated and cannot resume serving or writing, disaster recovery may restore a compatible Volume Backup onto a different registered App Node and reassign the same App without losing its configuration, Domains or history. Disconnection alone is not proof of isolation, and this exception permits neither ordinary moves nor automatic failover.

Restoring files does not authorize startup or traffic. The Admin must explicitly authorize the recovered App to run, subject to [Recovery Mode](0027-restoration-is-not-a-restart.md) when applicable.
