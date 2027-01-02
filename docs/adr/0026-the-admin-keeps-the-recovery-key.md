# The Admin keeps the Recovery Key, Pantalan keeps only the public key

Scheduled Installation Backups must run unattended without keeping a decryption secret on the Node that might be lost. Pantalan encrypts with a public key; the Admin keeps the matching Recovery Key separately from the installation and its backup destination. Replacing the public key protects future copies only: the fingerprint on each copy identifies which Recovery Key it still needs.

Anyone with the public key can encrypt a copy. Pantalan therefore signs each Installation Backup, and restoration checks the signature against the installation's signing fingerprint kept independently in the Admin's Recovery Kit. Trusting a key supplied only by the artifact would let a substitute copy name its own signer.

Amendment: the Admin may send the Recovery Kit to Pantalan to [verify a downloaded copy in the Dashboard](0030-an-independent-verifier-signs-backup-receipts.md). Pantalan uses the Recovery Key in memory for that check and never stores or logs it. Generating a kit in the Dashboard already creates the key on the Node, so this repeats an exposure rather than adding a new kind. An Admin who supplies their own public key never sends the private one.
