# An independent verifier signs Verification receipts

An upload does not prove that the Admin can retrieve and decrypt an Installation Backup, and Pantalan must not hold the Recovery Key (ADR 0026). A trusted verifier checks the retrieved copy off the Node and signs a Verification receipt with a separate private key; Pantalan holds only the verifier's public key, which the Admin can replace or revoke independently of the Recovery Kit.

The receipt binds the exact artifact to its installation, originating Release, recipient and capture and verification times. It attests to a past check, not continued availability or a successful restoration.

Amendment: an off-Node command line and a second key pair kept many Admins from verifying at all. With no verifier registered, the Dashboard also accepts a downloaded copy and its Recovery Kit, runs the same full check in memory and records the result unsigned under the same eligibility rules. This proves that the Admin holds a usable copy and kit, but not against a compromised Node, which could claim a pass. Registering a verifier keeps the stronger guarantee: the Dashboard check is then refused and only signed receipts count.
