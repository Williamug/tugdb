# TugDB test lab

A cPanel → VPS world in Docker for testing TugDB against realistic servers and hostile data. Every password here is fake.

```bash
make lab-up && make lab-seed && PAUSE=1 make lab-demo
make lab-down
```

- Guided tour: [docs/guides/lab-demo.md](../../docs/guides/lab-demo.md)
- Everything else (servers, credentials, data, oracle, experiments): [docs/guides/test-lab.md](../../docs/guides/test-lab.md)
