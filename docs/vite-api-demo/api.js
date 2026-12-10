import { createServer } from 'node:http';

const server = createServer((request, response) => {
  if (request.method !== 'GET' || request.url !== '/api/time') {
    response.writeHead(404).end();
    return;
  }
  response.writeHead(200, {
    'Content-Type': 'application/json',
    'Cache-Control': 'no-store',
  });
  response.end(JSON.stringify({ time: new Date().toISOString() }));
});

server.listen(8000, '127.0.0.1', () => {
  console.log('Clock API listening on http://127.0.0.1:8000');
});
