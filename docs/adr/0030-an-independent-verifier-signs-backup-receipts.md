# An independent verifier signs Verification receipts

An upload does not prove that the Admin can retrieve and decrypt an Installation Backup, and Pantalan must not hold the Recovery Key (ADR 0026). A trusted verifier checks the retrieved copy off the Node and signs a Verification receipt with a separate private key; Pantalan holds only the verifier's public key, which the Admin can replace or revoke independently of the Recovery Kit.

The receipt binds the exact artifact to its installation, originating Release, recipient and capture and verification times. It attests to a past check, not continued availability or a successful restoration.
