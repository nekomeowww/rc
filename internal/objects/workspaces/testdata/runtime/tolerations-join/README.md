# tolerations-join

The Workspace and a matching RuntimeDefinition both set tolerations, and one
toleration appears on both sides. ADR 0016 joins tolerations and removes
duplicates, and tolerations never conflict: the definition's tolerations come
first, then the Workspace's, and the shared toleration appears once.
