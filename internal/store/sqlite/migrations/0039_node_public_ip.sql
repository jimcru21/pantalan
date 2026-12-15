-- The Public IP the Admin set for an added App Node, in place of the one
-- its Node agent reports; '' when unset. The Node Pantalan is installed on
-- keeps PANTALAN_PUBLIC_IP and leaves it empty.
ALTER TABLE nodes ADD COLUMN public_ip_override TEXT NOT NULL DEFAULT '';
