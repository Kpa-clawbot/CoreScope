-- MCOimg E2E seed (tests/e2e/test-mco-image-e2e.js). Generated: four GRP_TXT
-- messages in #mcoimg-e2e: plain text, a 48x22 im3 image, a 16x12 legacy im:
-- image, a damaged im3 that must stay text and a 128x128 im4 drawing; then a 4x4 im3 picture sent as
-- channel data (GRP_DATA, data type 0x0120), stored as the ingestor stores it
-- (cmd/ingestor/mcoimg.go). hash = ComputeContentHash(raw_hex) (payload type +
-- payload); ids are out-of-band negatives like the #1791 seed.
-- Apply after migration: sqlite3 <db> < test-fixtures/mcoimg/e2e-seed.sql
INSERT INTO transmissions(id,raw_hex,hash,first_seen,route_type,payload_type,payload_version,decoded_json,channel_hash,last_seen)
  VALUES (-1000101,'15006d636f696d672d65326531303030313031','173a090fe064be56',strftime('%Y-%m-%dT%H:%M:%SZ','now','-40 seconds'),1,5,0,'{"type":"CHAN","channel":"#mcoimg-e2e","decryptionStatus":"decrypted","text":"Dave: plain text next to the images","sender":"Dave"}','#mcoimg-e2e',CAST(strftime('%s','now','-40 seconds') AS INTEGER));
INSERT INTO observations(transmission_id,observer_idx,direction,snr,rssi,score,path_json,timestamp,resolved_path,raw_hex)
  VALUES (-1000101,1,'rx',6.5,-91,0,'[]',CAST(strftime('%s','now','-40 seconds') AS INTEGER),'[]','15006d636f696d672d65326531303030313031');
INSERT INTO transmissions(id,raw_hex,hash,first_seen,route_type,payload_type,payload_version,decoded_json,channel_hash,last_seen)
  VALUES (-1000102,'15006d636f696d672d65326531303030313032','177931f8e8a9d2f1',strftime('%Y-%m-%dT%H:%M:%SZ','now','-30 seconds'),1,5,0,'{"type":"CHAN","channel":"#mcoimg-e2e","decryptionStatus":"decrypted","text":"Alice: im3:2nTxb8bL@u#f!+~Xv(}LpQrfRJ+tBMPKr*JTvu0t6EbJbeD\"%qhto7o)L(:>=5Mf%u}\"[7EE%MACq%H\"EA","sender":"Alice"}','#mcoimg-e2e',CAST(strftime('%s','now','-30 seconds') AS INTEGER));
INSERT INTO observations(transmission_id,observer_idx,direction,snr,rssi,score,path_json,timestamp,resolved_path,raw_hex)
  VALUES (-1000102,1,'rx',6.5,-91,0,'[]',CAST(strftime('%s','now','-30 seconds') AS INTEGER),'[]','15006d636f696d672d65326531303030313032');
INSERT INTO transmissions(id,raw_hex,hash,first_seen,route_type,payload_type,payload_version,decoded_json,channel_hash,last_seen)
  VALUES (-1000103,'15006d636f696d672d65326531303030313033','1b1908175306b00c',strftime('%Y-%m-%dT%H:%M:%SZ','now','-20 seconds'),1,5,0,'{"type":"CHAN","channel":"#mcoimg-e2e","decryptionStatus":"decrypted","text":"Bob: im:bN?)&AbL_v..%y.psZ9ZZuy5F*rImnDFYMhB","sender":"Bob"}','#mcoimg-e2e',CAST(strftime('%s','now','-20 seconds') AS INTEGER));
INSERT INTO observations(transmission_id,observer_idx,direction,snr,rssi,score,path_json,timestamp,resolved_path,raw_hex)
  VALUES (-1000103,1,'rx',6.5,-91,0,'[]',CAST(strftime('%s','now','-20 seconds') AS INTEGER),'[]','15006d636f696d672d65326531303030313033');
INSERT INTO transmissions(id,raw_hex,hash,first_seen,route_type,payload_type,payload_version,decoded_json,channel_hash,last_seen)
  VALUES (-1000104,'15006d636f696d672d65326531303030313034','09a93fdeede3be70',strftime('%Y-%m-%dT%H:%M:%SZ','now','-10 seconds'),1,5,0,'{"type":"CHAN","channel":"#mcoimg-e2e","decryptionStatus":"decrypted","text":"Carol: im3:g/5Wzzzzzzzz","sender":"Carol"}','#mcoimg-e2e',CAST(strftime('%s','now','-10 seconds') AS INTEGER));
INSERT INTO observations(transmission_id,observer_idx,direction,snr,rssi,score,path_json,timestamp,resolved_path,raw_hex)
  VALUES (-1000104,1,'rx',6.5,-91,0,'[]',CAST(strftime('%s','now','-10 seconds') AS INTEGER),'[]','15006d636f696d672d65326531303030313034');
INSERT INTO transmissions(id,raw_hex,hash,first_seen,route_type,payload_type,payload_version,decoded_json,channel_hash,last_seen)
  VALUES (-1000106,'15006d636f696d672d65326531303030313036','4ce1bccfc88bf7f3',strftime('%Y-%m-%dT%H:%M:%SZ','now','-3 seconds'),1,5,0,'{"type":"CHAN","channel":"#mcoimg-e2e","decryptionStatus":"decrypted","text":"Heidi: im4:uWkWTDSVDD\"9+^mNQDjlh`9azK%M_Q!ZhlN/il3Z(M0*/Qa/?+(EP~Gw{o:MG~JOj|HeCi%Ft+]z\")RihXAMA","sender":"Heidi"}','#mcoimg-e2e',CAST(strftime('%s','now','-3 seconds') AS INTEGER));
INSERT INTO observations(transmission_id,observer_idx,direction,snr,rssi,score,path_json,timestamp,resolved_path,raw_hex)
  VALUES (-1000106,1,'rx',6.5,-91,0,'[]',CAST(strftime('%s','now','-3 seconds') AS INTEGER),'[]','15006d636f696d672d65326531303030313036');
INSERT INTO transmissions(id,raw_hex,hash,first_seen,route_type,payload_type,payload_version,decoded_json,channel_hash,last_seen)
  VALUES (-1000105,'19006d636f696d672d65326531303030313035','dae53f4b69aab527',strftime('%Y-%m-%dT%H:%M:%SZ','now','-5 seconds'),1,6,0,'{"type":"GRP_DATA","channel":"#mcoimg-e2e","channelHash":171,"channelHashHex":"AB","decryptionStatus":"decrypted","dataType":288,"dataLen":17,"decryptedBlob":"054672616e6b137a010c4204040404e001","text":"Frank: im3:g/N\"UXbLi\"+>BA","sender":"Frank"}','#mcoimg-e2e',CAST(strftime('%s','now','-5 seconds') AS INTEGER));
INSERT INTO observations(transmission_id,observer_idx,direction,snr,rssi,score,path_json,timestamp,resolved_path,raw_hex)
  VALUES (-1000105,1,'rx',6.5,-91,0,'[]',CAST(strftime('%s','now','-5 seconds') AS INTEGER),'[]','19006d636f696d672d65326531303030313035');
