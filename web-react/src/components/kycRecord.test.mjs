import assert from 'node:assert/strict';
import test from 'node:test';
import { kycChanges, kycDocumentLink, kycExpiry } from './kycRecord.ts';

test('removed attachment and optional fields are explicitly cleared, unrelated identity fields never sent', () => {
  const form = {
    kyc_type: 'personal', real_name: ' Test ', id_doc_number: 'X', id_doc_front_url: undefined,
    id_doc_back_url: 'https://example.test/scan?key=a', company_name: 'alternate', status: 'approved',
    is_default: false, reject_reason: 'old', expire_at: '2030-01-01', validity_type: 'long_term',
  };
  const data = kycChanges(form);
  assert.equal(data.real_name, 'Test');
  assert.equal(data.id_doc_front_url, '');
  assert.equal(data.id_doc_back_url, form.id_doc_back_url);
  assert.equal(data.expire_at, '');
  assert.equal(data.reject_reason, '');
  assert.equal(data.is_default, false);
  assert.equal('company_name' in data, false);
  assert.ok(!('id_doc_front_url' in kycChanges({ ...form, kyc_type: 'enterprise' })));
});

test('fixed expiry is a document date, sent as a Go YYYY-MM-DD date without converting local midnight to UTC', () => {
  const data = kycChanges({ kyc_type: 'enterprise', status: 'rejected', reject_reason: ' Detail ',
    tax_registration_url: 'https://example.test/tax', expire_at: '2030-02-03', validity_type: 'fixed' });
  assert.equal(data.expire_at, '2030-02-03');
  assert.equal(data.reject_reason, 'Detail');
  assert.equal(data.tax_registration_url, 'https://example.test/tax');
  assert.equal(kycExpiry('2030-02-03T00:00:00Z'), '2030-02-03');
  assert.equal(kycExpiry(null), '');
});

test('attachment viewer supports signed PDF links, local assets and HTTP(S) only', () => {
  assert.equal(kycDocumentLink('https://example.test/uploads/doc.PDF?sig=test'), 'https://example.test/uploads/doc.PDF?sig=test');
  assert.equal(kycDocumentLink('/files/t.jpg'), '/files/t.jpg');
  assert.equal(kycDocumentLink('file:///doc.jpg'), null);
  assert.equal(kycDocumentLink(''), null);
});
