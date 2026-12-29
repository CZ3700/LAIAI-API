import test from 'node:test';
import assert from 'node:assert/strict';
import { dashboardScope } from './dashboardScope.ts';

test('personal dashboards always request the current user, including staff', () => {
  assert.deepEqual(dashboardScope(''), {scope: 'self'});
  assert.deepEqual(dashboardScope(), {scope: 'self'});
});

test('admin dashboards let the backend apply its role checks on any admin path', () => {
  assert.deepEqual(dashboardScope('/admin'), {});
  assert.deepEqual(dashboardScope('/ops'), {});
});
