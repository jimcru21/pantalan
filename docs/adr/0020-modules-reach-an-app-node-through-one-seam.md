---
status: accepted
---

# Modules reach an App Node through one seam with two adapters

What Pantalan does on an **App Node** (use its Docker, wait for an upstream to answer, take its **Traffic**, find its **Public IP**, hold its **Certificates**) was written twice, once for the Node Pantalan is installed on and once for an added one, with the choice made wherever it was needed. A module now asks one lookup, `service.AppNodes`, for the App Node with an ID and uses the `AppNode` it gets the same way whichever Node it is. Two adapters stand behind it: a local one, built from the ports Pantalan uses on its own Node, and a link one, built from the **Node agent**'s link. So a new thing to do on an App Node is one method with two adapters, never a new branch in its callers.

## Considered Options

- **Branch at each call site**, as before. Dropped: each feature paid for both paths again, and it was easy to miss one.
- **Run a Node agent on Pantalan's own Node too**, so that there is only the link. One path for real, but it puts a service, a connection and a secret between Pantalan and the Docker and proxy beside it.

## Consequences

- An added App Node whose Node agent isn't connected fails at once with one error, `ErrNotConnected`, from the lookup and from each call on the link. Two methods of the link adapter don't fail that way: its Docker is given all the same and fails once used, and its Public IP is then the one the Admin set, or unknown. The local adapter never returns it. What to do then (fail, wait, skip) stays the caller's.
- Only the adapters set how long a short call may take: the link one for each of its own, and both for reading all the App Node's containers for **Usage**, so that no Node holds up the others' there.
- The **Build Node** runs no **Apps**, so it isn't behind this seam: builds, its registry and its **Node refresh** use its link directly.
- Rules about a Node itself, such as that Pantalan's own can't be removed, still ask which Node it is. So do the Domains Pantalan's own HTTPS listener serves, and the Deployment Log lines that name an added App Node: neither does anything on a Node.
